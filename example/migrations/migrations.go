// Package migrations owns the example application's schema.
//
// It shows the shape a host uses: one registry holding both the host's own DDL
// and Darkhold's, run by the host's migrator, in the host's own order.
package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"

	darkhold "github.com/moeghifar/darkhold/pkg"
)

// The host's own migrations. Embedded, so the built binary carries them.
//
//go:embed sql/*.sql
var sqlFS embed.FS

// Registry returns every migration this application runs: Darkhold's, then the
// host's own.
//
// Darkhold contributes a registry, not a migration run. Folding it in here is
// what keeps a single ordered sequence — 00001 is Darkhold's schema, 00002 is
// this application's table, and bun's bookkeeping covers both.
func Registry() (*migrate.Migrations, error) {
	registry := migrate.NewMigrations()

	darkholdDDL, err := darkhold.Migrations()
	if err != nil {
		return nil, fmt.Errorf("darkhold migrations: %w", err)
	}
	for _, m := range darkholdDDL.Sorted() {
		registry.Add(m)
	}

	own, err := fs.Sub(sqlFS, "sql")
	if err != nil {
		return nil, fmt.Errorf("open embedded migrations: %w", err)
	}
	if err := registry.Discover(own); err != nil {
		return nil, fmt.Errorf("discover host migrations: %w", err)
	}

	return registry, nil
}

// Up applies every pending migration.
func Up(ctx context.Context, db *bun.DB) error {
	registry, err := Registry()
	if err != nil {
		return err
	}

	m := migrate.NewMigrator(db, registry)
	if err := m.Init(ctx); err != nil {
		return fmt.Errorf("migrator init: %w", err)
	}
	if _, err := m.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// Vendor writes Darkhold's schema into dir as a plain up/down pair.
//
// The alternative to Registry() above, for a host that does not use bun's
// migrator: copy the two files into your own migrations directory and run them
// with goose, golang-migrate, Flyway, or psql. The `--bun:split` markers in them
// are SQL comments, so every one of those tools ignores them.
func Vendor(dir string) ([]string, error) {
	up, down, err := darkhold.MigrationSQL()
	if err != nil {
		return nil, fmt.Errorf("read darkhold schema: %w", err)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}

	files := []struct {
		name string
		body []byte
	}{
		{"20260802000001_darkhold_up.sql", up},
		{"20260802000001_darkhold_down.sql", down},
	}

	written := make([]string, 0, len(files))
	for _, f := range files {
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, f.body, 0o644); err != nil {
			return written, fmt.Errorf("write %s: %w", path, err)
		}
		written = append(written, path)
	}

	return written, nil
}
