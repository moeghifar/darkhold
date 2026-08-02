# Running Darkhold

The standalone binary. If you want to embed Darkhold in your own application
instead, see [embedding.md](embedding.md).

## Quick start

```sh
make pg-up                 # a disposable Postgres on :55432
cp .env.example .env       # local configuration

go run main.go db up       # create the three tables
go run main.go schema sync # register the built-in content types
go run main.go             # start the server
```

`go run main.go` with no arguments runs `serve` — the binary is a server first.

## Configuration

Configuration comes from the environment. In development, `envy` also reads a
`.env` file; production builds drop that support entirely (see [Docker](#docker)).

| Variable | Default | Purpose |
| --- | --- | --- |
| `DB_DSN` | **required** | Postgres connection string |
| `DB_MAX_POOL` | `10` | Maximum open connections |
| `APP_NAME` | `darkhold` | Name shown in `--help` and `--version` |
| `APP_ENV` | `local` | Free-form environment label |
| `APP_PORT` | `8080` | HTTP port, once the HTTP presenter exists |
| `LOG_LEVEL` | `info` | `debug` \| `info` \| `warn` \| `error` |
| `LOG_FORMAT` | `json` | `json` \| `text` |

**A missing `DB_DSN` aborts startup.** That is deliberate: a service that boots
on half a configuration fails later, further from the cause, and in production.

```
panic: config: var `DB_DSN` is required
```

## Commands

```
darkhold serve                       start the service (the default command)
darkhold db up                       apply pending migrations
darkhold db rollback                 revert the last applied group
darkhold db status                   show which migrations have been applied
darkhold db create --name <name>     scaffold a new migration pair
darkhold schema sync                 register the built-in content types
darkhold schema list                 list registered content types
darkhold --version
darkhold --help
```

Run them with `go run main.go <command>`, or build once with `make build` and
run `./darkhold <command>`.

### `db up`

Migrations never run on boot. A process that migrates at startup migrates once
per replica, concurrently, during a rolling deploy — so it is an explicit
command.

The whole schema is a single migration, `00001_darkhold`, applied in one
transaction:

```
$ go run main.go db status
00001_darkhold                           2026-08-02 10:48:54
```

### `schema sync`

Registers every content type Darkhold ships with — currently `users` — through
the same service the API uses. It is **idempotent**, so it is safe on every
deploy:

```
$ go run main.go schema sync
users                v1    created

$ go run main.go schema sync
users                v1    unchanged
```

An unchanged schema writes nothing. A changed one bumps the version in place.
Comparison is semantic, not byte-for-byte — `json_schema` is a `jsonb` column
and Postgres normalizes whitespace and key order on the way in, so a byte
comparison would report every schema as changed on every run.

### `serve`

```
$ go run main.go
time=… level=INFO msg="darkhold started" version=local env=local presenters=none
^C
time=… level=INFO msg="shutdown signal received, stopping"
```

`presenters=none` is accurate: the HTTP presenter is not built yet.
`serve --http` fails with a clear error rather than starting a server that
serves nothing.

## Docker

```sh
docker build -t darkhold --build-arg VERSION="$(git describe --tags --always)" .
docker run --rm -e DB_DSN="postgres://…" darkhold db up
docker run --rm -e DB_DSN="postgres://…" -p 8080:8080 darkhold
```

The image builds with `-tags libgo_envy_slim`, which drops `.env`/godotenv
support: in a container, configuration comes from the real environment, and a
binary that reads a file that is never there is dead weight. It runs as
`nonroot` on a distroless base.

## Development

```sh
make pg-up          # disposable Postgres on :55432
make test           # full suite with the race detector
make test-unit      # no Docker needed — integration tests skip themselves
make lint           # gofmt + go vet
make ci             # the release gate: fmt, tidy, vet, tests, example
make pg-down
```

Integration tests need `DARKHOLD_TEST_DSN`; `make test` sets it. Each test gets
its own Postgres schema, created and dropped around it, so they can run in
parallel without seeing each other's tables.

`make ci` is what must pass before anything is called done. It ends by running
the example host application against a real database — if embedding breaks, the
gate fails.
