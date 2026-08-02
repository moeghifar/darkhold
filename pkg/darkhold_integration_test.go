package darkhold_test

import (
	"bytes"
	"context"
	"log/slog"
	"runtime"
	"testing"
	"testing/fstest"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"

	"github.com/moeghifar/darkhold/internal/pgtest"
	schemasvc "github.com/moeghifar/darkhold/module/content/service/schema"
	darkhold "github.com/moeghifar/darkhold/pkg"
)

// hostMigrations mimics what an embedded host does: build its own registry,
// fold Darkhold's DDL into it, and add its own tables alongside.
func hostMigrations(t *testing.T) *migrate.Migrations {
	t.Helper()

	reg, err := darkhold.Migrations()
	if err != nil {
		t.Fatalf("darkhold.Migrations: %v", err)
	}

	host := migrate.NewMigrations()
	for _, m := range reg.Sorted() {
		host.Add(m)
	}

	// The host's own table, discovered from its own filesystem. Not
	// MustRegister: that helper derives the migration name from the calling
	// file, which a _test.go file cannot satisfy.
	own := fstest.MapFS{
		"20260802000100_host_invoices.tx.up.sql": &fstest.MapFile{
			Data: []byte(`CREATE TABLE host_invoices (id BIGSERIAL PRIMARY KEY, note TEXT)`),
		},
		"20260802000100_host_invoices.tx.down.sql": &fstest.MapFile{
			Data: []byte(`DROP TABLE IF EXISTS host_invoices`),
		},
	}
	if err := host.Discover(own); err != nil {
		t.Fatalf("discover host migrations: %v", err)
	}

	return host
}

func migratedHost(t *testing.T) (*bun.DB, context.Context) {
	t.Helper()

	db := pgtest.DB(t)
	ctx := context.Background()

	m := migrate.NewMigrator(db, hostMigrations(t))
	if err := m.Init(ctx); err != nil {
		t.Fatalf("migrator init: %v", err)
	}
	if _, err := m.Migrate(ctx); err != nil {
		t.Fatalf("host migrate: %v", err)
	}
	return db, ctx
}

// The host owns migration timing. Darkhold contributes a registry, not a
// migration run — which is what lets its tables land in the same ordered pass as
// the host's own.
func TestHostRunsDarkholdDDLInItsOwnMigrator(t *testing.T) {
	db, ctx := migratedHost(t)

	for _, table := range []string{"darkhold_schemas", "darkhold_objects", "darkhold_object_index", "host_invoices"} {
		var exists bool
		err := db.NewRaw(
			"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = ? AND table_name = ?)",
			pgtest.Schema(t), table,
		).Scan(ctx, &exists)
		if err != nil {
			t.Fatalf("check %s: %v", table, err)
		}
		if !exists {
			t.Errorf("%s was not created by the host's migrator", table)
		}
	}
}

// New is inert. A constructor that opened its own pool or started a background
// sweeper would take resource decisions away from the host.
func TestNewIsInert(t *testing.T) {
	db, _ := migratedHost(t)

	beforeGoroutines := runtime.NumGoroutine()
	beforeConns := db.DB.Stats().OpenConnections

	// A logger the host configured. New must leave it alone; silently replacing
	// the process default is the kind of bug that gets reported as "our logs
	// changed format after an upgrade".
	var buf bytes.Buffer
	hostLogger := slog.New(slog.NewTextHandler(&buf, nil))
	slog.SetDefault(hostLogger)

	dh, err := darkhold.New(db, darkhold.Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if dh == nil {
		t.Fatal("New returned nil")
	}

	if slog.Default() != hostLogger {
		t.Error("New replaced the host's default logger")
	}
	if after := db.DB.Stats().OpenConnections; after != beforeConns {
		t.Errorf("New changed open connections from %d to %d", beforeConns, after)
	}
	if after := runtime.NumGoroutine(); after > beforeGoroutines {
		t.Errorf("New started %d goroutine(s)", after-beforeGoroutines)
	}
}

func TestNewRejectsNilDatabase(t *testing.T) {
	if _, err := darkhold.New(nil, darkhold.Options{}); err == nil {
		t.Fatal("expected New to reject a nil handle rather than panic later")
	}
}

// This is the criterion that decides whether Darkhold is a library or a separate
// database wearing a library's clothes. If a host cannot roll back a Darkhold
// write with its own transaction, it cannot compose Darkhold with its own tables.
func TestHostTransactionRollbackUndoesDarkholdWrites(t *testing.T) {
	db, ctx := migratedHost(t)

	dh, err := darkhold.New(db, darkhold.Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO host_invoices (note) VALUES ('draft')`); err != nil {
		t.Fatalf("host write: %v", err)
	}
	if _, err := dh.WithTx(tx).Schemas.Register(ctx, "article", "Article",
		[]byte(`{"type":"object"}`)); err != nil {
		t.Fatalf("darkhold write inside host tx: %v", err)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	var schemas, invoices int
	if err := db.NewRaw(`SELECT count(*) FROM darkhold_schemas`).Scan(ctx, &schemas); err != nil {
		t.Fatalf("count schemas: %v", err)
	}
	if err := db.NewRaw(`SELECT count(*) FROM host_invoices`).Scan(ctx, &invoices); err != nil {
		t.Fatalf("count invoices: %v", err)
	}

	if schemas != 0 {
		t.Errorf("%d schema rows survived the host's rollback", schemas)
	}
	if invoices != 0 {
		t.Errorf("%d host rows survived the rollback", invoices)
	}
}

// Registration is idempotent so it can run on every deploy. A second sync with
// an unchanged file must write nothing at all.
func TestSyncSchemasIsIdempotent(t *testing.T) {
	db, ctx := migratedHost(t)

	dh, err := darkhold.New(db, darkhold.Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	first, err := dh.SyncSchemas(ctx)
	if err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if len(first) == 0 {
		t.Fatal("sync registered nothing; schema/*.json is not embedded")
	}
	for _, r := range first {
		if r.Outcome != schemasvc.OutcomeCreated || r.Version != 1 {
			t.Errorf("%s: got %s at v%d, want created at v1", r.Key, r.Outcome, r.Version)
		}
	}

	second, err := dh.SyncSchemas(ctx)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	for _, r := range second {
		if r.Outcome != schemasvc.OutcomeUnchanged || r.Version != 1 {
			t.Errorf("%s: got %s at v%d, want unchanged at v1", r.Key, r.Outcome, r.Version)
		}
	}

	var rows int
	if err := db.NewRaw(`SELECT count(*) FROM darkhold_schemas`).Scan(ctx, &rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != len(first) {
		t.Fatalf("schemas holds %d rows after two syncs, want %d", rows, len(first))
	}
}

func TestSyncRegistersTheUsersContentType(t *testing.T) {
	db, ctx := migratedHost(t)

	dh, err := darkhold.New(db, darkhold.Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := dh.SyncSchemas(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}

	users, err := dh.Schemas.GetByKey(ctx, "users")
	if err != nil {
		t.Fatalf("GetByKey(users): %v", err)
	}
	if users.Name != "Users" {
		t.Errorf("name = %q, want %q", users.Name, "Users")
	}
	if users.Version != 1 {
		t.Errorf("version = %d, want 1", users.Version)
	}

	// The stored body must still validate the payloads the file does — a schema
	// mangled on the way into jsonb would pass registration and fail every write.
	if err := schemasvc.ValidateInstance(users.JSONSchema,
		[]byte(`{"state":"PENDING_ACTIVATION","policy":{}}`)); err != nil {
		t.Errorf("stored schema rejects a valid user: %v", err)
	}
	if err := schemasvc.ValidateInstance(users.JSONSchema,
		[]byte(`{"state":"BLOCKED","policy":{}}`)); err == nil {
		t.Error("stored schema lost the BLOCKED-requires-block invariant")
	}
}

// A changed body bumps the version in place. The row is updated, not duplicated:
// schemas.key is a non-partial UNIQUE, so one key is one row by construction.
func TestRegisterBumpsVersionInPlace(t *testing.T) {
	db, ctx := migratedHost(t)

	dh, err := darkhold.New(db, darkhold.Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := dh.Schemas.Register(ctx, "article", "Article",
		[]byte(`{"type":"object"}`)); err != nil {
		t.Fatalf("register: %v", err)
	}

	res, err := dh.Schemas.Register(ctx, "article", "Article",
		[]byte(`{"type":"object","required":["slug"]}`))
	if err != nil {
		t.Fatalf("re-register: %v", err)
	}
	if res.Outcome != schemasvc.OutcomeUpdated || res.Schema.Version != 2 {
		t.Fatalf("got %s at v%d, want updated at v2", res.Outcome, res.Schema.Version)
	}

	var rows int
	if err := db.NewRaw(`SELECT count(*) FROM darkhold_schemas WHERE key = 'article'`).Scan(ctx, &rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 1 {
		t.Fatalf("key 'article' has %d rows, want 1", rows)
	}
}

func TestSyncRejectsAnInvalidSchemaBeforeWriting(t *testing.T) {
	db, ctx := migratedHost(t)

	dh, err := darkhold.New(db, darkhold.Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := dh.Schemas.Register(ctx, "broken", "Broken", []byte(`{"type": 42}`)); err == nil {
		t.Fatal("expected an invalid schema to be rejected")
	}

	var rows int
	if err := db.NewRaw(`SELECT count(*) FROM darkhold_schemas WHERE key = 'broken'`).Scan(ctx, &rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 0 {
		t.Fatalf("an invalid schema wrote %d rows", rows)
	}
}
