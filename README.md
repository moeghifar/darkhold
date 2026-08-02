# Darkhold

A schema-driven, single-store headless CMS. Content lives as schema-less JSONB in
one `darkhold_objects` table; each object belongs to a content type defined in `darkhold_schemas` as
a JSON Schema. Anything queryable is pushed — at write time, in the same
transaction — into a typed columnar index (`darkhold_object_index`), giving native
btree/GIN performance and DB-enforced uniqueness on dynamic fields.

Three tables. The JSON Schema is the single source of truth for structure,
validation, form rendering, indexing, uniqueness and relations.

**Documentation:** [running it](docs/running.md) · [importing it](docs/embedding.md) ·
[manual integration](docs/manual-integration.md) ·
[users & auth use case](docs/usecase/users-and-auth.md) ·
[concepts and status](docs/README.md)

## Two ways to use it

**As a library (mode 2 — supported today).** Your application owns the process;
Darkhold contributes DDL and services.

```go
import darkhold "github.com/moeghifar/darkhold/pkg"
```

**The schema.** One up file and one down file, to copy into your own migrations
directory — statements are separated by `--bun:split`, a SQL comment, so any
tool can run them:

```go
up, down, _ := darkhold.MigrationSQL()
os.WriteFile("migrations/00001_darkhold_up.sql", up, 0o644)   // number it to fit your sequence
os.WriteFile("migrations/00001_darkhold_down.sql", down, 0o644)
```

Or fold the registry into a bun migrator alongside your own tables:

```go
ddl, _ := darkhold.Migrations()
for _, m := range ddl.Sorted() {
    registry.Add(m)
}
```

**The wired instance**, when you want the whole thing:

```go
dh, err := darkhold.New(db, darkhold.Options{})   // opens no connection, starts no goroutine
results, err := dh.SyncSchemas(ctx)               // register built-in content types, idempotent

// Compose with your own tables in one transaction: both writes land, or neither.
tx, _ := db.BeginTx(ctx, nil)
dh.WithTx(tx).Schemas.Register(ctx, "invoice", "Invoice", body)
tx.Exec(`INSERT INTO host_invoices ...`)
tx.Commit()
```

**Layer by layer**, when you want to substitute a piece. The repository is an
interface, so wrap it — caching, tracing, a different store — and hand your own
implementation to the service:

```go
repo := darkhold.NewSchemaRepository(db)          // any bun.IDB: *bun.DB or a tx
svc  := darkhold.NewSchemaService(repo)           // takes the interface, not the struct

svc.Register(ctx, "article", "Article", body)
```

**Query directly** when the service API is not enough. The row models are
exported:

```go
var rows []darkhold.ObjectModel
db.NewSelect().Model(&rows).
    Where("schema_key = ?", "users").
    Where("data->>'state' = ?", "ACTIVE").
    Scan(ctx)
```

Reading this way is safe. Writing bypasses validation, `unique_key` derivation
and index sync — use the services for writes.

A complete, runnable host application is in [`example/`](example) — `main.go`,
`app/`, `migrations/`:

```sh
make pg-up
go run example/main.go
```

Full guide: **[docs/embedding.md](docs/embedding.md)**.

**As a standalone API (mode 1 — not built yet).** An agnostic HTTP API over
whatever schemas are registered, with no Go code written by the consumer. It is
mode 2 plus a presenter; `darkhold serve --http` currently fails loudly rather
than serving nothing.

### Public API

Everything in `pkg` is a thin re-export of the real implementation under
`module/` — the types are aliases and the constructors forward, so there is no
second definition to drift.

| Symbol | Purpose |
| --- | --- |
| `MigrationSQL()` | The schema as one up file and one down file, to copy |
| `Migrations()` | The same DDL as a bun registry, for a bun migrator |
| `New(db, Options{})` | Wire the whole thing onto a host-owned `*bun.DB` |
| `NewSchemaRepository(db)` | Repository on any `bun.IDB` — a `*bun.DB` or a transaction |
| `NewSchemaService(repo)` | Service on the `SchemaRepository` **interface** |
| `BuiltinSchemas()` | The embedded content type documents |
| `ValidateSchema` / `ValidatePayload` | Draft 2020-12 validation |
| `BuildUniqueKey` / `Canonical` | Natural-key derivation — the one implementation |
| `(*Darkhold).WithTx(tx)` | An instance whose writes run on the host's transaction |
| `(*Darkhold).SyncSchemas(ctx)` | Register the built-in content types, idempotently |
| `(*Darkhold).Schemas` | Content type service: `Register`, `GetByKey`, `List` |

Types: `Schema`, `SchemaModel`, `ObjectModel`, `IndexModel`, `ValueType`,
`IndexDirective`, `Projection`, `SchemaRepository`, `SchemaService`,
`RegisterResult`, `Outcome`, `ErrNotFound`.

No `infra` type, no `config.Config`, and no raw bun handle is exposed.

## Commands

Run with `go run main.go <command>`, or build once with `make build`.

```
darkhold serve                       start the service
darkhold db up | rollback | status   migrations (never run on boot)
darkhold db create --name <name>     scaffold a migration
darkhold schema sync                 register the built-in content types
darkhold schema list                 list registered content types
darkhold --version
```

Configuration comes from the environment: `DB_DSN` (required), `APP_NAME`,
`APP_ENV`, `APP_PORT`, `LOG_LEVEL`, `LOG_FORMAT`, `DB_MAX_POOL`. A missing
required variable aborts startup rather than booting half-configured.

For local development, `cp .env.example .env` — envy reads it automatically.
Production builds use `-tags libgo_envy_slim`, which drops `.env` support
entirely, so a container is configured only by its real environment.

## Development

```
make pg-up              disposable Postgres on :55432
make test               full suite, race detector on
make test-unit          no Docker needed; integration tests skip themselves
make ci                 the release gate: fmt, tidy, vet, tests, example
make pg-down
```

## Layout

```
main.go           entry point — `go run main.go` starts the server
cmd/              climd command builders
config/           typed Config, loaded by libgo/envy
infra/            connections to external systems
lib/              process-wide foundation (slog setup)
migrations/       exported bun/migrate registry + embedded SQL
module/content/   the bounded context: entity, repository, service, usecase, presenter
pkg/              the embeddable facade — what a host application imports
pkg/schema/       built-in content types, as JSON Schema documents
docs/             how to run it, how to import it
example/          a runnable host application — main.go, app/, migrations/
```

## License

[Apache License 2.0](LICENSE) — see [NOTICE](NOTICE) for the third-party modules
Darkhold depends on.

Conventions, layer boundaries and the release gate are in [AGENTS.md](AGENTS.md).
