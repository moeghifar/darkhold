// Package migrations owns Darkhold's DDL.
//
// The registry is exported so an embedded host can fold Darkhold's migrations
// into its own migrator run, in its own order, alongside its own tables. Up and
// Rollback exist for the standalone binary; a host is not required to use them.
//
// Migrations are append-only. Never edit a file that has been applied — add a
// new one.
package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sync"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"
)

// sqlFS holds the migration files. They are embedded, so a built binary carries
// its own DDL and needs nothing on disk.
//
//go:embed sql/*.sql
var sqlFS embed.FS

// discover is memoised rather than run from init(): package-level init that
// touches global state makes import order load-bearing. Discovery only reads
// in-memory metadata, so calling it lazily costs nothing.
var discover = sync.OnceValues(func() (*migrate.Migrations, error) {
	sub, err := fs.Sub(sqlFS, "sql")
	if err != nil {
		return nil, fmt.Errorf("migrations: open embedded fs: %w", err)
	}

	m := migrate.NewMigrations()
	if err := m.Discover(sub); err != nil {
		return nil, fmt.Errorf("migrations: discover: %w", err)
	}
	return m, nil
})

// Name is the single migration Darkhold ships. The whole schema is one up file
// and one down file so a host can copy the pair into its own migrations
// directory and run it with whatever tool it already uses.
//
// The timestamp prefix is not decoration. bun identifies a migration by its
// numeric prefix alone — `00001_init` and `00001_darkhold` are both named
// "00001". A host that already applied its own `00001` and then folds Darkhold
// in would have Darkhold's migration treated as already applied: zero
// statements run, no error reported, and the tables silently absent until the
// first query fails. A 14-digit timestamp cannot collide with a host's
// hand-numbered sequence.
const Name = "20260802000001_darkhold"

// Prefix is the numeric identity bun derives from Name. A host merging
// registries can check for a clash against its own migrations.
const Prefix = "20260802000001"

// SQL returns the schema as two copyable files: everything Darkhold needs, and
// its exact reverse.
//
// The statements are separated by `--bun:split` markers. Those are SQL
// comments, so any other migration tool — goose, golang-migrate, Flyway, psql —
// can run the files unchanged.
func SQL() (up, down []byte, err error) {
	up, err = sqlFS.ReadFile("sql/" + Name + ".tx.up.sql")
	if err != nil {
		return nil, nil, fmt.Errorf("migrations: read up: %w", err)
	}

	down, err = sqlFS.ReadFile("sql/" + Name + ".tx.down.sql")
	if err != nil {
		return nil, nil, fmt.Errorf("migrations: read down: %w", err)
	}

	return up, down, nil
}

// Registry returns Darkhold's migration registry.
//
// A host application folds these into its own migrator:
//
//	reg, err := migrations.Registry()
//	for _, m := range reg.Sorted() {
//	    hostMigrations.Add(m)
//	}
//
// The returned registry is shared; callers must not mutate it.
func Registry() (*migrate.Migrations, error) {
	return discover()
}

// Up applies every pending migration.
func Up(ctx context.Context, db *bun.DB) error {
	m, err := migrator(ctx, db)
	if err != nil {
		return err
	}

	group, err := m.Migrate(ctx)
	if err != nil {
		return fmt.Errorf("migrations: migrate: %w", err)
	}
	if group.IsZero() {
		return nil
	}
	return nil
}

// Rollback reverts the last applied migration group.
func Rollback(ctx context.Context, db *bun.DB) error {
	m, err := migrator(ctx, db)
	if err != nil {
		return err
	}

	if _, err := m.Rollback(ctx); err != nil {
		return fmt.Errorf("migrations: rollback: %w", err)
	}
	return nil
}

// Status reports every known migration and whether it has been applied.
func Status(ctx context.Context, db *bun.DB) (migrate.MigrationSlice, error) {
	m, err := migrator(ctx, db)
	if err != nil {
		return nil, err
	}

	ms, err := m.MigrationsWithStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrations: status: %w", err)
	}
	return ms, nil
}

// Create scaffolds an empty transactional SQL migration pair on disk. It is a
// development helper for the standalone repo and writes relative to dir.
func Create(ctx context.Context, dir, name string) ([]string, error) {
	reg := migrate.NewMigrations(migrate.WithMigrationsDirectory(dir))
	m := migrate.NewMigrator(nil, reg)

	files, err := m.CreateTxSQLMigrations(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("migrations: create: %w", err)
	}

	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	return paths, nil
}

// migrator builds a Migrator and ensures bun's bookkeeping tables exist.
func migrator(ctx context.Context, db *bun.DB) (*migrate.Migrator, error) {
	reg, err := Registry()
	if err != nil {
		return nil, err
	}

	m := migrate.NewMigrator(db, reg)
	if err := m.Init(ctx); err != nil {
		return nil, fmt.Errorf("migrations: init: %w", err)
	}
	return m, nil
}
