# Embedding Darkhold

Importing Darkhold into your own Go application. Your program owns `main`, the
database handle, and the process; Darkhold contributes DDL and services.

A complete, runnable version of everything below is in [`example/`](../example):

```sh
make pg-up
go run example/main.go
```

## Install

```sh
go get github.com/moeghifar/darkhold
```

```go
import darkhold "github.com/moeghifar/darkhold/pkg"
```

The directory is `pkg`; the package inside it is `darkhold`. Use the explicit
alias — `pkg.New(...)` at a call site tells a reader nothing.

Everything in that package is a **re-export**: the types are aliases and the
constructors forward to the real implementation under `module/`. Nothing is
defined twice, so a `darkhold.Schema` is the internal type, not a copy of it.

## What Darkhold will never do to your process

These are enforced by tests, not by convention, because they are the difference
between a library and a framework:

- **Opens no connection.** You pass a `*bun.DB` you already configured.
- **Reads no environment variable.** Configuration is yours; nothing below
  `cmd/` calls `os.Getenv`.
- **Starts no goroutine.** No background sweepers, no workers.
- **Never calls `slog.SetDefault`.** Your logger stays your logger.
- **Never exits the process.** Every failure is a returned, wrapped error.

## 1. The schema

Darkhold needs three tables. Two ways to create them.

### If you use bun's migrator

Fold Darkhold's registry into your own, so its DDL and yours run in one ordered
pass with one bookkeeping table:

```go
registry := migrate.NewMigrations()

darkholdDDL, err := darkhold.Migrations()
if err != nil {
    return err
}
for _, m := range darkholdDDL.Sorted() {
    registry.Add(m)
}

// Your own migrations, numbered after Darkhold's 00001.
registry.Discover(myMigrationsFS)

migrator := migrate.NewMigrator(db, registry)
migrator.Init(ctx)
migrator.Migrate(ctx)
```

See [`example/migrations/migrations.go`](../example/migrations/migrations.go).

### If you use anything else

The whole schema is one up file and one down file. Write them into your own
migrations directory and run them with goose, golang-migrate, Flyway, or psql:

```go
up, down, err := darkhold.MigrationSQL()
os.WriteFile("migrations/00001_darkhold_up.sql", up, 0o644)
os.WriteFile("migrations/00001_darkhold_down.sql", down, 0o644)
```

The files contain `--bun:split` markers between statements. Those are SQL
comments; every other tool ignores them.

## 2. Wiring

### The whole thing

```go
dh, err := darkhold.New(db, darkhold.Options{})
if err != nil {
    return err
}

// Register the content types Darkhold ships with. Idempotent — call it on
// every boot.
results, err := dh.SyncSchemas(ctx)

dh.Schemas.Register(ctx, "invoice", "Invoice", body)
```

`Options` is empty today, on purpose: every field there is a support burden
forever, so a setting earns its place only once it cannot be defaulted. The
parameter exists so adding one later is not a breaking change for you.

### Layer by layer

When you want to substitute a piece, build the layers yourself:

```go
repo := darkhold.NewSchemaRepository(db)   // any bun.IDB — a *bun.DB or a tx
svc  := darkhold.NewSchemaService(repo)    // takes the interface, not the struct
```

`NewSchemaService` accepts the `SchemaRepository` **interface**. That is the
extension point: wrap the real repository and the service cannot tell.

```go
type tracingRepository struct {
    darkhold.SchemaRepository   // embed: override one method, forward the rest
}

func (r *tracingRepository) GetByKey(ctx context.Context, key string) (darkhold.Schema, error) {
    slog.Debug("schema lookup", "key", key)
    return r.SchemaRepository.GetByKey(ctx, key)
}

svc := darkhold.NewSchemaService(&tracingRepository{
    SchemaRepository: darkhold.NewSchemaRepository(db),
})
```

Caching, metrics, tenant scoping, or a different store entirely — all of it fits
here without forking Darkhold or asking it for a hook.

## 3. Transactions

Repositories take `bun.IDB`, not `*bun.DB`, so they accept a transaction. This is
what lets you compose Darkhold's tables with your own atomically:

```go
db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
    if _, err := tx.NewInsert().Model(&invoice).Exec(ctx); err != nil {
        return err
    }

    svc := darkhold.NewSchemaService(darkhold.NewSchemaRepository(tx))
    if _, err := svc.Register(ctx, "invoice", "Invoice", body); err != nil {
        return err   // rolls back the insert above too
    }
    return nil
})
```

The wired instance has the same capability:

```go
dh.WithTx(tx).Schemas.Register(ctx, "invoice", "Invoice", body)
```

Without this, Darkhold would be a separate database wearing a library's
clothes — your rows and its rows could disagree after a partial failure.

## 4. Validation

```go
// Is this a valid JSON Schema? Check before registering.
err := darkhold.ValidateSchema(body)

// Does this payload satisfy a content type? Map failures to HTTP 422.
err := darkhold.ValidatePayload(schema.JSONSchema, payload)
```

Validate against the schema **read back from the database**, not against the
constant in your source. What validates a payload must be what is actually
registered, or the two drift the first time someone edits one and not the other.

Both take raw JSON, not decoded values: the validator needs numbers as
`json.Number` to tell `1` from `1.0` when checking `"integer"`, and a caller who
reached for `encoding/json` would get that wrong invisibly.

## 5. Querying directly

The row models are exported, so you can query Darkhold's storage when the
service API is not enough:

```go
var rows []darkhold.SchemaModel
db.NewSelect().
    Model(&rows).
    Where("json_schema->'properties'->'slug'->>'x-unique' = ?", "true").
    Scan(ctx)
```

`SchemaModel`, `ObjectModel` and `IndexModel` map to the three tables.

**Reading this way is safe. Writing through it is not** — it bypasses schema
validation, `unique_key` derivation, and index synchronisation. Use the services
for writes.

## Errors

Match on the sentinel, never on the message:

```go
if _, err := dh.Schemas.GetByKey(ctx, key); errors.Is(err, darkhold.ErrNotFound) {
    return http.StatusNotFound
}
```

Every error is wrapped, so `errors.Is` works through the layers. The mapping the
rest of the system assumes:

| Condition | HTTP |
| --- | --- |
| Malformed JSON, bad operator type | 400 |
| `darkhold.ErrNotFound` | 404 |
| Unique violation (SQLSTATE 23505) | 409 |
| Payload fails schema validation | 422 |

## API reference

| Symbol | Purpose |
| --- | --- |
| `Migrations()` | DDL as a bun registry |
| `MigrationSQL()` | DDL as one up file and one down file |
| `New(db, Options{})` | Wire everything onto a host-owned `*bun.DB` |
| `(*Darkhold).WithTx(tx)` | An instance whose writes run on your transaction |
| `(*Darkhold).SyncSchemas(ctx)` | Register the built-in content types, idempotently |
| `(*Darkhold).Schemas` | `Register`, `GetByKey`, `List` |
| `NewSchemaRepository(db bun.IDB)` | Repository over a handle or a transaction |
| `NewSchemaService(repo SchemaRepository)` | Service over the repository interface |
| `BuiltinSchemas()` | The embedded content type documents, as an `fs.FS` |
| `ValidateSchema(body)` | Is this a valid draft 2020-12 schema? |
| `ValidatePayload(schema, payload)` | Does this payload satisfy that schema? |
| `BuildUniqueKey(p, data, id)` | Derive an object's natural key |
| `Canonical(v, valueType)` | Normalize one value the way Darkhold does |

Types: `Schema`, `SchemaModel`, `ObjectModel`, `IndexModel`, `ValueType`,
`IndexDirective`, `Projection`, `SchemaRepository`, `SchemaService`,
`RegisterResult`, `Outcome`, `ErrNotFound`.

No `infra` type, no `config.Config`, and no raw bun handle is exposed.

## Two traps worth knowing

**`uuid.DefaultFormat` is a mutable global** in `flexstack/uuid`. Setting it to
base58 changes `Format()` and `MarshalText()` for your whole process. Darkhold's
key derivation uses `String()`, which is hard-wired to canonical RFC-4122, so it
is immune — but if you derive keys yourself, use `String()` too. Following the
global would mean rows already written stop colliding, and uniqueness silently
switches off.

**Schema versions are not history.** A changed schema body bumps `version` on
the same row; the previous body is gone, and objects written against it are not
re-validated. Reconciling them is a reindex, which is not built yet (M6).
