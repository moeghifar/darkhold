# Darkhold documentation

Two ways to use Darkhold, plus worked domains built on it.

| | |
| --- | --- |
| [running.md](running.md) | Run it as a standalone service — `go run main.go`, the CLI, configuration, Docker |
| [embedding.md](embedding.md) | Import it into your own Go application — the `pkg` API, migrations, extension points |
| [manual-integration.md](manual-integration.md) | Copy the DDL, own your models and repositories, import only the rules that must not diverge |
| [usecase/](usecase/) | Worked domains — users and authentication on the three tables |

Not sure which of the two integration routes? The short version: **embed** if you
want Darkhold's data layer and will take M2–M4 as they land; **manual** if you
already have a migration pipeline and repository convention and want to keep
them. Either way, step 5 of the manual guide applies — schema validation and
`unique_key` derivation should come from `darkhold/pkg`, because divergence
there is silent.

A runnable host application lives in [`example/`](../example). It exercises every
integration point end to end:

```sh
make pg-up            # a disposable Postgres on :55432
go run example/main.go
```

## What exists today

Darkhold is built in milestones. Being honest about the boundary matters more
than the feature list:

| Area | Status |
| --- | --- |
| The three tables — `darkhold_schemas`, `darkhold_objects`, `darkhold_object_index` | **Done** |
| Content type registry: register, version, validate, list | **Done** |
| Embedding: migrations, services, transaction composition | **Done** |
| Object CRUD — creating and reading content objects | **Not built** (M2) |
| The indexer — projecting fields into `darkhold_object_index` | **Not built** (M3) |
| Query language — filter, sort, paginate | **Not built** (M4) |
| Relations and `populate` | **Not built** (M5) |
| HTTP API | **Not built** — `serve --http` fails loudly rather than serving nothing |

So today Darkhold is usable as a **schema registry with database-enforced
storage for content**: you can declare content types, validate payloads against
them, and version them safely. The tables that hold objects and their index
exist and are correct, but nothing writes to them yet.

## Concepts

**Built-in content types.** Darkhold ships six, all for the auth domain:
`users`, `user_identities`, `user_credentials`, `user_sessions`,
`user_histories`, `user_tokens`. `schema sync` registers them. See
[usecase/users-and-auth.md](usecase/users-and-auth.md).

**Content type.** A JSON Schema (draft 2020-12) stored as a row in `darkhold_schemas`,
keyed by a short name like `users` or `invoice`. It is the single source of truth
for structure, validation, form rendering, indexing, uniqueness, and relations.

**`x-` annotations.** Custom keywords Darkhold reads when compiling a schema.
The JSON Schema validator ignores them, so a schema carrying them stays a valid
JSON Schema everywhere else.

| Keyword | Meaning |
| --- | --- |
| `x-index: true` | Emit this field into `darkhold_object_index` so it can be filtered and sorted |
| `x-index-type: …` | Force the typed column: `string`, `number`, `bool`, `datetime`, `uuid`, `fulltext` |
| `x-unique: true` | Contribute this field to the object's derived `unique_key`, enforced by Postgres |
| `x-ref: "<type>"` | This field is a UUID referencing another content type |

**Version.** Registering a changed schema body bumps `version` in place, on the
same row — one key is one row, because `darkhold_objects.schema_key` references
`darkhold_schemas.key` and a foreign key cannot target a partial index. Existing objects
are **not** re-validated against the new version; reconciling them is a reindex,
which is M6 and not built. Treat a schema change to a type with live data as an
open question, not a solved one.

**`unique_key`.** Uniqueness on dynamic JSONB fields is a derived natural key on
`darkhold_objects`, enforced by one partial unique index. It is composed from the fields
marked `x-unique`, falling back to `<schema_key>:<id>` when a type declares
none. The derivation is exported as `darkhold.BuildUniqueKey` precisely because
everything must agree on it: a host deriving keys differently would create
duplicates that no constraint rejects.
