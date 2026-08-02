package migrations_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"

	"github.com/moeghifar/darkhold/internal/pgtest"
	"github.com/moeghifar/darkhold/migrations"
)

// hostRegistry is an application that already has its own migrations, numbered
// from 1 the way most projects start.
func hostRegistry(t *testing.T, withDarkhold bool) *migrate.Migrations {
	t.Helper()

	reg := migrate.NewMigrations()

	own := fstest.MapFS{
		"00001_init.tx.up.sql":       &fstest.MapFile{Data: []byte(`CREATE TABLE host_first (id INT)`)},
		"00001_init.tx.down.sql":     &fstest.MapFile{Data: []byte(`DROP TABLE IF EXISTS host_first`)},
		"00002_accounts.tx.up.sql":   &fstest.MapFile{Data: []byte(`CREATE TABLE host_accounts (id INT)`)},
		"00002_accounts.tx.down.sql": &fstest.MapFile{Data: []byte(`DROP TABLE IF EXISTS host_accounts`)},
	}
	if err := reg.Discover(own); err != nil {
		t.Fatalf("discover host migrations: %v", err)
	}

	if withDarkhold {
		ddl, err := migrations.Registry()
		if err != nil {
			t.Fatalf("darkhold registry: %v", err)
		}
		for _, m := range ddl.Sorted() {
			reg.Add(m)
		}
	}

	return reg
}

func migrateWith(t *testing.T, db *bun.DB, reg *migrate.Migrations) int {
	t.Helper()
	ctx := context.Background()

	m := migrate.NewMigrator(db, reg)
	if err := m.Init(ctx); err != nil {
		t.Fatalf("migrator init: %v", err)
	}
	group, err := m.Migrate(ctx)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return len(group.Migrations)
}

func assertTables(t *testing.T, db *bun.DB, tables ...string) {
	t.Helper()
	ctx := context.Background()

	for _, table := range tables {
		var exists bool
		err := db.NewRaw(
			"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = ? AND table_name = ?)",
			pgtest.Schema(t), table,
		).Scan(ctx, &exists)
		if err != nil {
			t.Fatalf("check %s: %v", table, err)
		}
		if !exists {
			t.Errorf("table %s was never created", table)
		}
	}
}

// The adoption path: an application has been running on its own migrations for
// months, then adds Darkhold and migrates again.
//
// This is the scenario that fails silently if Darkhold's migration shares a
// numeric prefix with one the host has already applied. bun identifies a
// migration by that prefix alone, so a collision makes Darkhold's DDL look
// already-applied: zero statements run, the migrator reports success, and the
// tables are simply absent until the first query fails.
func TestAdoptedAfterHostMigrationsAlreadyRan(t *testing.T) {
	db := pgtest.DB(t)

	// Day 1: the host migrates alone.
	if applied := migrateWith(t, db, hostRegistry(t, false)); applied != 2 {
		t.Fatalf("host applied %d migrations, want 2", applied)
	}
	assertTables(t, db, "host_first", "host_accounts")

	// Day 2: the host adopts Darkhold.
	if applied := migrateWith(t, db, hostRegistry(t, true)); applied != 1 {
		t.Fatalf("adopting Darkhold applied %d migrations, want 1 — a prefix "+
			"collision makes it look already-applied", applied)
	}
	assertTables(t, db, "host_first", "host_accounts", "darkhold_schemas", "darkhold_objects", "darkhold_object_index")

	// Day 3: nothing left to do.
	if applied := migrateWith(t, db, hostRegistry(t, true)); applied != 0 {
		t.Fatalf("re-running applied %d migrations, want 0", applied)
	}
}

// The greenfield path: host and Darkhold migrations land together.
func TestAdoptedFromTheStart(t *testing.T) {
	db := pgtest.DB(t)

	if applied := migrateWith(t, db, hostRegistry(t, true)); applied != 3 {
		t.Fatalf("applied %d migrations, want 3", applied)
	}
	assertTables(t, db, "host_first", "host_accounts", "darkhold_schemas", "darkhold_objects", "darkhold_object_index")
}

// Darkhold's prefix must stay outside the range a host numbers by hand.
func TestPrefixCannotCollideWithHandNumberedMigrations(t *testing.T) {
	reg, err := migrations.Registry()
	if err != nil {
		t.Fatalf("Registry: %v", err)
	}

	sorted := reg.Sorted()
	if len(sorted) != 1 {
		t.Fatalf("got %d migrations, want 1", len(sorted))
	}

	if got := sorted[0].Name; got != migrations.Prefix {
		t.Fatalf("bun derived name %q, but migrations.Prefix is %q — the constant "+
			"a host checks against is wrong", got, migrations.Prefix)
	}

	// 14 digits: a timestamp, not a sequence number. Anything short enough to
	// collide with 00001, 001 or 1 is a bug.
	if len(migrations.Prefix) != 14 {
		t.Fatalf("prefix %q is %d digits, want a 14-digit timestamp",
			migrations.Prefix, len(migrations.Prefix))
	}
}
