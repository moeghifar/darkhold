// Package pgtest gives integration tests a real Postgres to run against.
//
// There is no testcontainers dependency: the DSN comes from DARKHOLD_TEST_DSN,
// and `make test-integration` supplies it from a disposable container. Tests
// skip when it is unset, so `go test ./...` stays useful without Docker.
package pgtest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
)

// DSNEnv names the environment variable holding the test database DSN.
const DSNEnv = "DARKHOLD_TEST_DSN"

// DB returns a connection to a schema-isolated database for one test.
//
// Each caller gets its own Postgres schema, dropped on cleanup, so tests that
// create and drop tables cannot see each other's work and can run in parallel.
func DB(t *testing.T) *bun.DB {
	t.Helper()

	dsn := os.Getenv(DSNEnv)
	if dsn == "" {
		t.Skipf("%s not set; skipping integration test", DSNEnv)
	}

	// A Postgres identifier is limited to 63 bytes and cannot contain the
	// characters Go puts in subtest names.
	name := sanitize(t.Name())

	admin := open(t, dsn)
	ctx := context.Background()

	if _, err := admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+name+" CASCADE"); err != nil {
		t.Fatalf("drop schema %s: %v", name, err)
	}
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatalf("create schema %s: %v", name, err)
	}
	if err := admin.Close(); err != nil {
		t.Fatalf("close admin connection: %v", err)
	}

	db := open(t, dsn+"&search_path="+name)

	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test db: %v", err)
		}

		cleanup := open(t, dsn)
		defer cleanup.Close()
		if _, err := cleanup.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+name+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", name, err)
		}
	})

	return db
}

// Schema returns the Postgres schema name a test's tables live in, for queries
// against pg_indexes and friends.
func Schema(t *testing.T) string {
	t.Helper()
	return sanitize(t.Name())
}

func open(t *testing.T, dsn string) *bun.DB {
	t.Helper()

	sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	db := bun.NewDB(sqldb, pgdialect.New())

	if err := db.PingContext(context.Background()); err != nil {
		t.Fatalf("connect to %s: %v", DSNEnv, err)
	}
	return db
}

// sanitize turns a Go test name into a legal, collision-free identifier.
func sanitize(name string) string {
	out := make([]rune, 0, len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			out = append(out, r)
		case r >= 'A' && r <= 'Z':
			out = append(out, r+('a'-'A'))
		default:
			out = append(out, '_')
		}
	}

	s := "t_" + string(out)
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

// MustExec runs a statement and fails the test on error.
func MustExec(t *testing.T, db bun.IDB, query string, args ...any) {
	t.Helper()

	if _, err := db.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", truncate(query), err)
	}
}

func truncate(s string) string {
	if len(s) <= 80 {
		return s
	}
	return fmt.Sprintf("%s…", s[:80])
}
