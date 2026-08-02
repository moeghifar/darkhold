# Manual integration

Adopting Darkhold's *design* into an existing application without handing it
your data layer: you copy the DDL, you own the models and repositories, and you
import only the parts where diverging would be dangerous.

This is a legitimate choice, not a fallback. If your team already has a
migration pipeline, a repository convention, and DBAs who review SQL, the
manual path fits that better than a library dependency. See
[embedding.md](embedding.md) for the other route.

## The tables are already prefixed

```
darkhold_schemas
darkhold_objects
darkhold_object_index
```

That is the shipped naming, chosen so the tables drop into an existing database
without colliding and so ownership is obvious at a glance — in a schema holding
`docs`, `parses`, `invoices` and `customers`, nobody has to ask who owns
`darkhold_objects`.

**So the usual reason to rename is already handled.** Keep the names and you can
use everything: the repositories, the models, the pure functions.

### If you rename anyway

You might, if your house style demands a product prefix of your own. Know the one
hard consequence first: **Darkhold's repositories have the table name compiled
into the bun model** (`bun:"table:darkhold_schemas"`). Point them at renamed
tables and you get:

```
register schema "users": select schema "users":
  ERROR: relation "darkhold_schemas" does not exist (SQLSTATE=42P01)
```

| | Keep `darkhold_*` | Rename to your own prefix |
| --- | --- | --- |
| Collision with your tables | already impossible | impossible |
| `darkhold.NewSchemaRepository` / `NewSchemaService` | **yes** | **no** — write your own |
| `darkhold.ObjectModel` and friends | yes | yes, with `ModelTableExpr` |
| `BuildUniqueKey`, `Canonical`, `ValidatePayload` | yes | **yes** — table-agnostic |

Renaming costs you steps 3–4 below, a few hundred lines. It buys naming
consistency and nothing else.

---

## Step 1 — copy the DDL

Take `migrations/sql/20260802000001_darkhold.tx.up.sql` and its `.down.sql`
counterpart. That is the whole schema: three tables, fifteen indexes, in one
file each.

Either copy the files out of the repo, or generate them:

```go
up, down, _ := darkhold.MigrationSQL()
```

Copy it as-is and you are done with this step. The rest of this section applies
only if you are re-prefixing.

### If you are re-prefixing

Rename **five** things, not three. Missing the constraint names is the usual
mistake — they surface in error messages and in the `UniqueConstraint(err)` value
your handlers switch on, so a half-rename fails only on the error path.

| Rename | To (example: `acme_`) |
| --- | --- |
| `darkhold_schemas`, `darkhold_objects`, `darkhold_object_index` | `acme_schemas`, `acme_objects`, `acme_object_index` |
| `REFERENCES darkhold_schemas(key)` | `REFERENCES acme_schemas(key)` |
| `REFERENCES darkhold_objects(id)` | `REFERENCES acme_objects(id)` |
| `uq_darkhold_objects_unique_key`, `idx_darkhold_objects_*` | `uq_acme_objects_unique_key`, … |
| `ix_darkhold_idx_*` | `ix_acme_idx_*` |

Postgres names the primary keys after the table, so `darkhold_objects_pkey`
becomes `acme_objects_pkey` on its own.

**Do not "tidy" the DDL while you are in there.** Four things in that file look
redundant and are not:

- `uq_darkhold_objects_unique_key` is **partial** on `deleted_at IS NULL`. Make it a plain
  `UNIQUE` column and a soft-deleted user's email can never be re-registered.
- `darkhold_schemas.key` is **not** partial — a foreign key cannot target a partial index.
  This asymmetry is deliberate.
- `idx_darkhold_objects_page` ends in `id DESC`. `created_at` is not unique, and keyset
  pagination over a non-unique key drops or repeats rows at page boundaries.
- `ix_darkhold_idx_uuid` and `ix_darkhold_idx_uuid_scoped` look like duplicates. One is unscoped so
  the whole related graph is fetchable in a single scan; the other is scoped for
  when you want one type. Keep both and let the planner choose.

## Step 2 — make it one migration in your sequence

Number it to fit your own pipeline. If your migrations run `001…047`, this is
`048`:

```
migrations/048_darkhold_up.sql
migrations/048_darkhold_down.sql
```

The file contains `--bun:split` markers between statements. Those are SQL
comments — goose, golang-migrate, Flyway and psql ignore them. Only bun's
migrator treats them as separators. Strip them if they bother you; splitting on
`;` works too since no statement contains one.

**If you use bun and merge registries instead of copying**, read the collision
note in [embedding.md](embedding.md#if-your-application-already-has-migrations)
first. bun identifies a migration by its numeric prefix alone, and getting that
wrong silently skips the DDL.

## Step 3 — models

If you kept the table names, import them:

```go
var rows []darkhold.ObjectModel
db.NewSelect().Model(&rows).Where("schema_key = ?", "users").Scan(ctx)
```

If you renamed, you have two options.

**Reuse the model, override the table per query.** Verified to work — the column
mapping is what matters, and the table name is overridable:

```go
db.NewSelect().
    Model(&rows).
    ModelTableExpr("acme_objects AS o").
    Where("o.schema_key = ?", "users").
    Scan(ctx)
```

Cheap, but `ModelTableExpr` on **every** query is a footgun: forget it once and
the query silently targets `darkhold_objects`, which either does not exist or — worse in a
shared database — belongs to someone else.

**Or declare your own.** Preferred if you renamed. It is one struct per table:

```go
type Object struct {
    bun.BaseModel `bun:"table:acme_objects,alias:o"`

    ID        uuid.UUID      `bun:"id,pk,type:uuid,default:gen_random_uuid()"`
    SchemaKey string         `bun:"schema_key,notnull"`
    UniqueKey string         `bun:"unique_key,notnull"        json:"-"`
    Data      map[string]any `bun:"data,type:jsonb,notnull"`
    Status    string         `bun:"status,notnull,default:'draft'"`
    Version   int            `bun:"version,notnull,default:1"`

    CreatedAt time.Time  `bun:"created_at,notnull,default:now()"`
    UpdatedAt time.Time  `bun:"updated_at,notnull,default:now()"`
    DeletedAt *time.Time `bun:"deleted_at,soft_delete,nullzero"`
}
```

Copy the field tags from
[`module/content/repository/`](../module/content/repository/) verbatim. Two that
matter:

- `UniqueKey` is `json:"-"`. It is derived internal state; accepting it from a
  request body lets a caller forge another object's identity.
- On `darkhold_object_index`, **every value column is a pointer**. The difference between
  *absent* and *zero* is load-bearing: `failed_count = 0` must produce a row with
  `TypeNumber` pointing at `0`, while an absent field produces no row at all.
  A plain `float64` cannot express that, and it is what makes `ne`/`nin` compile
  correctly to `NOT EXISTS`.

## Step 4 — repositories

Yours. Ordinary bun code against the models above — nothing Darkhold-specific
except the write path in step 5.

If you kept the table names, you can skip this and use
`darkhold.NewSchemaRepository(db)` / `NewSchemaService(repo)` directly, and wrap
them when you need caching or tracing.

## Step 5 — validation and `unique_key` come from `darkhold/pkg`

**This is the step that is not optional, and the reason the manual path is still
worth pairing with the dependency.**

```go
import darkhold "github.com/moeghifar/darkhold/pkg"

// Is this a valid JSON Schema? Before registering a content type.
err := darkhold.ValidateSchema(body)

// Does this payload satisfy the type? Map failures to 422.
err := darkhold.ValidatePayload(schema.JSONSchema, payload)

// Derive the natural key. Never hand-roll this.
key, err := darkhold.BuildUniqueKey(projection, data, id)

// Normalize a single value the way the indexer will.
s, err := darkhold.Canonical(v, darkhold.ValueDatetime)
```

None of these touch a table, so **renaming changes nothing here** — verified.

Why it must not be reimplemented: `BuildUniqueKey` and `Canonical` are the one
pair that must agree everywhere. Normalize a datetime to milliseconds instead of
microseconds, format `100.0` as `"100.0"` instead of `"100"`, or skip lowercasing
a UUID, and you produce two `unique_key` values for one logical row. **Postgres
accepts both.** You have created duplicate accounts that no constraint rejects,
and nothing fails until a customer reports it.

The same applies within your own codebase: if a write path and a lookup path
canonicalize differently, the lookup silently misses. One implementation, one
import.

Your object write path then looks like this — the same four steps Darkhold's
object service will perform at M2:

```go
func (r *Repo) Create(ctx context.Context, tx bun.IDB, schemaKey string, data map[string]any) (uuid.UUID, error) {
    schema, err := r.schemaByKey(ctx, tx, schemaKey)          // 1. your repository
    if err != nil {
        return uuid.Nil, err
    }

    payload, _ := json.Marshal(data)
    if err := darkhold.ValidatePayload(schema.JSONSchema, payload); err != nil {
        return uuid.Nil, fmt.Errorf("%w: %s", ErrUnprocessable, err)   // 422
    }

    id := uuid.Must(uuid.NewV4())
    key, err := darkhold.BuildUniqueKey(r.projection(schemaKey), data, id)   // 2. never hand-rolled
    if err != nil {
        return uuid.Nil, err
    }

    _, err = tx.NewInsert().Model(&Object{                    // 3. your model
        ID: id, SchemaKey: schemaKey, UniqueKey: key, Data: data,
    }).Exec(ctx)
    if infra.IsUniqueViolation(err) {                         // 4. 23505 -> 409
        return uuid.Nil, ErrConflict
    }
    return id, err
}
```

A worked version is [`example/app/auth.go`](../example/app/auth.go) —
`objectWriter` is exactly this, ~150 lines.

### The projection

`BuildUniqueKey` takes a `Projection`: the compiled list of which fields are
`x-unique`, in schema declaration order. `Compile()` is milestone M1 and is not
built, so today you write them by hand:

```go
var projections = map[string]*darkhold.Projection{
    "user_identities": {SchemaKey: "user_identities", Directives: []darkhold.IndexDirective{
        {Path: "kind", ValueType: darkhold.ValueString, IsUnique: true},
        {Path: "hash", ValueType: darkhold.ValueString, IsUnique: true},
    }},
}
```

**Order is load-bearing.** It fixes the segment order of `unique_key`, and a key
built in a different order would not collide with rows already stored — silently
disabling the constraint instead of failing. When `Compile()` lands, delete this
map and derive it from the schema.

## Step 6 — queries

Split it the way you suggested, and the split is the right one:

**Yours:** anything shaped by your domain — joins across your tables and
Darkhold's, reporting, custom filters, tenant scoping. You know your access
patterns; a generic query builder would only get in the way.

**Imported:** the pure functions, so a filter value is normalized the same way
the write path normalized it:

```go
// Looking up by a unique field: build the same key the writer built.
key, _ := darkhold.BuildUniqueKey(projections["user_identities"], map[string]any{
    "kind": "EMAIL",
    "hash": hashEmail(normalizeEmail(input)),
}, uuid.Nil)

var obj Object
db.NewSelect().Model(&obj).Where("unique_key = ?", key).Scan(ctx)
```

One index hit, no join. That is the design working as intended: the hot paths go
through `unique_key` or the primary key, and `darkhold_object_index` is only for filtering
and sorting on non-unique fields.

When you write your own index-backed queries later, two rules from
[research §Table 3] carry over:

- `(object_id, index_key)` is **not** unique — array fields emit one row per
  element, so you may only `JOIN` a single-valued field. Multi-valued fields need
  `EXISTS`, or you get duplicate rows.
- `ne` and `nin` must compile to `NOT EXISTS`, not `!=`. An absent field produces
  no index row at all, so `!=` silently excludes objects that never had the field.

## What you are taking on

Be clear-eyed about the split:

| Yours | Imported |
| --- | --- |
| DDL, migrations, ordering | — |
| Models, repositories, transactions | — |
| Object CRUD | — (M2 will offer it) |
| The indexer — writing `darkhold_object_index` | — (M3) |
| The query builder | — (M4) |
| Custom joins and reporting | — |
| — | Schema validation |
| — | `unique_key` derivation and value canonicalization |
| — | The DDL, as a source to copy |

The indexer and the query engine are the expensive parts, and on the manual path
they stay expensive: you will write them, or wait for M3/M4 and port. If you only
need `unique_key`-and-primary-key access — which covers every auth hot path, see
[usecase/users-and-auth.md](usecase/users-and-auth.md) — you may never need
either.

## Staying in sync

Pin the dependency to a commit and re-check on upgrade:

```
go get github.com/moeghifar/darkhold@<sha>
```

Three things to watch, because they are the ones that would silently break a
manual integration:

1. **`Canonical` changing its output format** for any type. That invalidates
   every stored `unique_key`. It would be a breaking change and announced as one,
   but assert on it: a two-line test that `Canonical(100.0, ValueNumber) == "100"`
   costs nothing and fails loudly.
2. **New columns or indexes in the DDL.** Diff `MigrationSQL()` against your
   copy on upgrade; the follow-up migration is yours to write.
3. **New content types** in `pkg/schema/`. `BuiltinSchemas()` returns them as an
   `fs.FS`; registering them is your call.
