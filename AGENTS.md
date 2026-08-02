# AGENTS.md

Entrypoint for AI coding agents working in this repo. Read this first.

This file holds **how we write code here** — nothing else. Product scope, data model, API
design, and milestones live in the brain vault (`research/` → `plan/` → `backlog/`), whose
location is in `.specify/AGENTS.md` (gitignored, never pushed). Read the current `backlog/`
card at the start of a session for *what* to build; read this file for *how*.

---

## Stack

Go · PostgreSQL · [uptrace/bun](https://github.com/uptrace/bun) (DB + migrations) ·
`github.com/moeghifar/libgo` (shared toolkit).

Reference implementation of the structure below: `github.com/moeghifar/mariana`. When a
layout or wiring question comes up, copy mariana rather than inventing a variant.

### libgo — use it instead of rolling your own

| Need | Use |
| --- | --- |
| Env/config loading | `libgo/pkg/envy` — `envy.Load(&cfg)`, tags `env` / `default` / `required` |
| CLI commands | `libgo/pkg/climd` — `climd.AppConfig{Commands: []climd.Command{...}}`, `climd.Execute(app)` |

Build with `-tags libgo_envy_slim` in containers to drop `.env`/godotenv support.

### Chosen over the obvious default

Both are enforced by `TestSupersededPackagesStayOut` — one codebase, one implementation.

| Instead of | Use | Why |
| --- | --- | --- |
| `encoding/json` | `github.com/goccy/go-json` | Drop-in: same API, `Number` and `RawMessage` are type aliases, map keys still sorted. Faster on the `map[string]any` shapes schema documents actually are. |
| `github.com/google/uuid` | `github.com/flexstack/uuid` | Zero-allocation parsing, v4/v7, base58, SQL `NULL` reads as nil rather than an error. |

Two traps these carry:

- **`uuid.DefaultFormat` is a mutable global.** `Format()` and `MarshalText()` follow it; `String()`
  is hard-wired to canonical RFC-4122. Anything that feeds a stored key — `unique_key` above all —
  must use `String()`, or existing rows stop colliding and uniqueness silently switches off.
- **goccy sorts map keys by default, `UnorderedMap()` turns that off.** Never pass it. Schema
  registration compares canonicalized JSON, and unsorted keys make every sync look like a change.

---

## Layout

```
main.go            entry point: config.Load() -> inject AppVersion -> cmd.Init(conf)
cmd/               one file per command (cmd.go, serve.go, migration.go, schema.go); built on climd
config/            typed Config struct, loaded by envy; imports only libgo + stdlib
infra/             connections to external systems (DB, HTTP/gRPC clients, SDKs)
lib/               process-wide foundation: slog setup, dependency-free helpers
migrations/        exported bun/migrate registry + embedded SQL; run via `db up`, never on boot
module/<ctx>/      one bounded context per directory
pkg/               the embeddable facade — the import path a host application uses (package darkhold)
pkg/schema/        built-in content types as JSON Schema documents (data, not DDL)
docs/              how to run it, how to import it
example/           a runnable host application (main.go, app/, migrations/) — proves mode 2 still works
internal/pgtest/   test-only Postgres helper
```

`main.go` is at the root, per mariana, so `go run main.go` works — and with no
arguments it runs `serve`, because the standalone binary is a server first.
The library facade therefore lives in `pkg/` — a directory holds exactly one
package, and the root belongs to `main`.

The directory is `pkg`, the package inside it is `darkhold`:

```go
import darkhold "github.com/moeghifar/darkhold/pkg"
darkhold.New(db, darkhold.Options{})
```

The mismatch is deliberate — `pkg.New(...)` at a call site says nothing. Import
it with the explicit alias above so tooling and readers agree.

The content type JSON lives under `pkg/schema/` for a mechanical reason:
`//go:embed` cannot reach outside its own directory tree, and the facade is what
embeds it.

### `pkg/` re-exports, it never defines

Every type there is an **alias** (`type Schema = entity.Schema`) and every
constructor **forwards**. Nothing is defined twice, so nothing can drift.

- Constructors take **interfaces**, not structs: `NewSchemaService(repo SchemaRepository)`.
  That is what lets a host wrap a layer instead of forking it.
- Repositories take `bun.IDB`, not `*bun.DB`, so a caller can pass a transaction.
- Row models are exported as the read escape hatch. Writing through them skips
  validation, `unique_key` derivation and index sync — say so wherever they are
  documented.

When a new module layer lands, add its alias and constructor to `pkg/types.go`.
A capability the facade does not expose does not exist for a host.

### Go version

Go 1.26. Pinned in `go.mod`.

### Commands

| Task              | Command                                     |
| ----------------- | ------------------------------------------- |
| Build             | `make build` (`make build-slim` for prod)   |
| Run (dev)         | `make run`                                  |
| Test (all)        | `make test` — race detector on              |
| Test (no Docker)  | `make test-unit`                            |
| Test (single)     | `go test -run TestName ./path/...`          |
| Lint              | `make lint`                                 |
| Migrate           | `make migrate`                              |
| Register schemas  | `make schema-sync`                          |
| Postgres for tests| `make pg-up` / `make pg-down`               |
| Full release gate | `make ci`                                   |

Each module is a vertical slice with five layers:

| Layer | Role | May import |
| --- | --- | --- |
| `entity` | pure domain types | nothing inward (stdlib / `lib` only) |
| `repository` | persistence for one model/table | `entity`, `infra`, `lib` |
| `service` | domain logic for one aggregate | `entity`, its own `repository`, `lib` |
| `usecase` | application logic; orchestrates services | `entity`, `service` interfaces, `lib` |
| `presenter` | transport adapters (api/grpc/consumer/cli) | `entity`, `usecase` interfaces, `lib` |

`module.go` wires the layers. Each layer's `interface.go` declares the contract it exposes
upward; the layer above depends on that interface, never the concrete struct.

### Non-negotiable boundaries

1. **`entity` imports nothing inward.** Repository/service map *into* entity types. This is
   what keeps the graph acyclic.
2. **Only `repository` may import `infra`.** No service, usecase, or presenter ever touches a
   raw DB handle or external client.
3. **A module never imports another module's internals** — cross-module calls go through the
   other module's published `usecase` interface (or an event).
4. **`lib` imports no app package.** It may import third-party libs including libgo; pass it
   plain option structs, not `config.Config`.
5. **Construction is bottom-up, data flow is top-down.** `serve` builds
   `lib → infra → repository → service → usecase → presenter`; a request travels the reverse.

---

## How to write code here

**The code is read before it is merged.** Every diff is reviewed line by line by a human who
wants to understand it, not skim it. That is the constraint that outranks cleverness: if a
reviewer has to reconstruct your reasoning, the code is wrong even when it works.

- **Write the smallest thing that fully solves the card.** Not the smallest thing that passes —
  the smallest thing that is *correct*, including the error paths.
- **Boring beats clever.** Reach for the stdlib, then an already-present dependency, then a few
  lines of our own. A new dependency for what ten lines do is a permanent cost for a one-time
  saving.
- **Delete rather than add.** If a change makes an existing helper redundant, remove the helper
  in the same diff.
- **Precision over volume.** No filler comments restating the code, no defensive checks for
  conditions the type system already forbids, no wrapper that only forwards.

### YAGNI is the default, not the verdict

Do not build for a future that hasn't been asked for. But do not use YAGNI to justify writing
the same thing three times, or to ship a shape that is known-wrong at the next card.

The distinction is **evidence, not imagination**:

- **Abstract on the third occurrence, not the first.** Two similar blocks are a coincidence;
  three are a pattern. One is nothing at all.
- **Abstract when the backlog already names the repeat.** If M1-02…06 will reuse a mechanism,
  writing it once with the second caller in mind is not speculation — it is a documented fact
  about work that is already carded.
- **Do not abstract on a hunch.** "We might need X" is not evidence. Write the concrete version
  and let the second caller force the shape.

When you consciously choose the concrete version over a general one — or the reverse — say so in
one line in your response, with the trigger that would change the call. Reviewing a decision is
cheap; discovering it later is not.

## Conventions

- **Errors:** always wrap — `fmt.Errorf("users.GetByID: %w", err)`. Never a bare `return` with
  named error returns; never a swallowed error.
- **Context first:** every method that does I/O takes `ctx context.Context` as its first arg.
- **Transactions** spanning services are threaded through `context` via a unit-of-work handle;
  repositories pull it out. Don't open a `*bun.Tx` in a service or usecase.
- **DB access is bun only** — no raw `database/sql`, no second ORM.
- **Migrations are append-only.** Never edit one that has been applied; add a new one. The
  base schema is deliberately a single `00001_darkhold` up/down pair so a host can copy it —
  changes after it are new files, never edits to that one.
- **Config fails fast:** `required:"true"` with no value panics at startup. Don't add fallbacks
  that let the service boot half-configured.
- **Logging** is stdlib `slog`, configured once in `lib.Init`. No `fmt.Println`, no logger
  passed through function signatures.
- **Naming:** a package's entrypoint file matches the package name (`cmd/cmd.go`,
  `lib/lib.go`).
- Run `gofmt` and `go vet`; keep exported identifiers documented where the name isn't obvious.

## Testing

- Table-driven tests, stdlib `testing` — no assertion framework.
- Mock at layer interfaces (`interface.go`), not at the DB.
- Anything touching real Postgres is an integration test and must clean up after itself.
- **Run the tests and vet before reporting a task complete.** Report failures with their
  output; do not work around them.

## Release gate — run before calling anything done

Not a suggestion. Every item is checked and the result reported with the evidence that
produced it. "I believe it passes" is not a pass; paste what the command printed.

**Build & shape**

- [ ] `go build ./...` succeeds — including the `libgo_envy_slim` build tag path
- [ ] `gofmt -l .` prints nothing
- [ ] `go vet ./...` is clean
- [ ] `go mod tidy` produces no diff — no stray or missing dependency

**Correctness**

- [ ] Every acceptance criterion on the card has a test, and the suite passes — output pasted
- [ ] `go test -race ./...` passes; anything touching sessions, counters, or caches is
      exercised concurrently, not just sequentially
- [ ] Migrations reverse: `up` → `down` → `up` leaves no residue
- [ ] Error paths are tested, not just the happy path

**Bugs the compiler won't catch** — read the diff once looking only for these:

- [ ] No swallowed error, no bare `return` on a named error return
- [ ] Every error wrapped with context (`fmt.Errorf("...: %w", err)`)
- [ ] `nil` and zero-value cases handled where the type permits them
- [ ] Anything that must be atomic actually runs in one transaction
- [ ] No goroutine started without a way for it to stop

**Security**

- [ ] Input validated at the trust boundary — every handler, every imported schema
- [ ] All SQL goes through bun's builder or bound parameters; **no string-concatenated SQL**,
      especially in the dynamic query builder where user input reaches column names
- [ ] No secret, token, password hash, or PII in logs or error messages returned to clients
- [ ] `encrypted_profile`-class fields are never indexed, logged, or echoed back
- [ ] Errors returned to clients say what is wrong, not how the internals work

**Lean**

- [ ] Nothing added that the card didn't need — no unused export, no dead branch, no interface
      with one implementation, no config knob for a constant
- [ ] No copy-pasted block that a third occurrence would have justified extracting
- [ ] The diff reads top to bottom without the reviewer needing an explanation from you

If an item fails and you cannot fix it inside the card's scope, **say so explicitly and name
it** — an unreported failure is the only outcome here that is unrecoverable.

## Executing a backlog card

Work is defined by one card at a time. The card lives in the vault's `backlog/`, not in this
repo — path is in `.specify/AGENTS.md`.

1. **Pick.** Take a card whose `status` is `todo`/`ready` and whose every `depends_on` card is
   `done`. Never start one with an unmet dependency; the dependency is there because the
   design decision it carries is not made yet.
2. **Read the spec, not the card, for design.** The card's frontmatter `spec:` points at the
   `research/` note that is the source of truth — DDL, JSON Schemas, query shapes all live
   there. A card deliberately does not restate them. If the two disagree, the spec wins and
   the card is stale.
3. **Scope is the card's `In` list.** Its `Out` list names the card that owns everything else.
   Work outside `In` is a new card, not a bigger diff.
4. **Acceptance criteria are the tests.** Each `GIVEN/WHEN/THEN` is one test, tagged `[unit]`
   or `[integration]` inline. Write them before the implementation; a criterion with no test
   is not done. Don't maintain a second list of tests somewhere else.
5. **Finish against Definition of Done.** Tick its checkboxes only with evidence — a passing
   run, not an intention.
6. **Update `status` in the card** as you move: `in_progress` when you start, `review` when
   the criteria pass. Set `done` only when the user says so.

### When implementation contradicts the spec

This happens, and it is the one thing that must not be papered over. Stop, say what the spec
assumes and what reality forces, and let the user decide. If the design changes, **the
`research/` note is updated in the same change** — a spec that has silently drifted from the
code is worse than no spec, because the next card is written against a lie.

Never write a workaround in code that contradicts a spec section without saying so.

## Working agreement

- **Ask before:** adding a dependency, editing an applied migration, changing the layer
  boundaries above, changing the 3-table design, or widening scope beyond the card's `In` list.
- **Don't:** commit or push unless asked; create files the card doesn't need; add speculative
  abstractions (an interface with one implementation, a config knob for a constant); mark a
  card `done` yourself.
- **Do:** work one card at a time; match surrounding code style; keep the diff minimal and
  reviewable; report failing tests with their output rather than working around them.
