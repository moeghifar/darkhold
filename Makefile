BINARY      := darkhold
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo local)
LDFLAGS     := -X main.AppVersion=$(VERSION)

# Disposable Postgres for integration tests. Nothing in it is worth keeping.
PG_CONTAINER := darkhold-test
PG_PORT      ?= 55432
TEST_DSN     ?= postgres://darkhold:darkhold@localhost:$(PG_PORT)/darkhold?sslmode=disable

.PHONY: build run test test-unit test-integration lint fmt tidy migrate rollback \
        schema-sync example pg-up pg-down ci

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) .

# The production build: no .env support, smaller binary.
build-slim:
	go build -tags libgo_envy_slim -ldflags "$(LDFLAGS)" -o $(BINARY) .

run: build
	./$(BINARY) serve

# Unit tests only. No Docker required; integration tests skip themselves.
test-unit:
	go test ./...

# The full suite. Integration tests need DARKHOLD_TEST_DSN.
test-integration:
	DARKHOLD_TEST_DSN="$(TEST_DSN)" go test -race ./...

test: test-integration

lint: fmt
	go vet ./...

fmt:
	@test -z "$$(gofmt -l . | tee /dev/stderr)" || (echo "gofmt found unformatted files"; exit 1)

tidy:
	go mod tidy
	@git diff --exit-code go.mod go.sum || (echo "go.mod/go.sum are not tidy"; exit 1)

migrate: build
	./$(BINARY) db up

rollback: build
	./$(BINARY) db rollback

schema-sync: build
	./$(BINARY) schema sync

# Proves consumption mode 2: a host application with its own main, its own
# connection, and its own migrator.
example:
	DB_DSN="$(TEST_DSN)" go run example/main.go

pg-up:
	docker rm -f $(PG_CONTAINER) 2>/dev/null || true
	docker run -d --name $(PG_CONTAINER) \
		-e POSTGRES_USER=darkhold -e POSTGRES_PASSWORD=darkhold -e POSTGRES_DB=darkhold \
		-p $(PG_PORT):5432 postgres:16-alpine
	@until docker exec $(PG_CONTAINER) pg_isready -U darkhold >/dev/null 2>&1; do sleep 1; done
	@echo "postgres ready on $(PG_PORT)"

pg-down:
	docker rm -f $(PG_CONTAINER) 2>/dev/null || true

# The release gate, in the order failures are cheapest to find.
ci: fmt tidy lint test-integration example
	@echo "release gate passed"
