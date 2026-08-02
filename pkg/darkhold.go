// Package darkhold is the embeddable surface of the Darkhold headless CMS.
//
// It is the one import path a host application needs:
//
//	import "github.com/moeghifar/darkhold/pkg"
//
// Everything here is a thin re-export of the real implementation under
// module/. Nothing is defined twice: the types are aliases and the constructors
// forward, so there is no second definition to drift out of sync.
//
// # Two ways in
//
// The wired instance, when you want the whole thing:
//
//	dh, _ := darkhold.New(db, darkhold.Options{})
//	dh.SyncSchemas(ctx)                     // register the built-in content types
//	dh.Schemas.Register(ctx, k, n, body)
//
// Or layer by layer, when you want to substitute a piece:
//
//	repo := darkhold.NewSchemaRepository(db)   // any bun.IDB: *bun.DB or a tx
//	svc  := darkhold.NewSchemaService(repo)    // takes the interface, not the struct
//
// The second form is what makes Darkhold extensible: SchemaRepository is an
// interface, so a host can wrap it — caching, tracing, a different store — and
// hand its own implementation to NewSchemaService.
//
// # Schema
//
// The DDL is one up file and one down file, copyable into a host's own
// migrations directory:
//
//	up, down, _ := darkhold.MigrationSQL()
//
// or folded into a bun migrator via Migrations().
//
// New opens no connection, reads no environment variable, starts no goroutine,
// and does not touch the host's default logger.
package darkhold

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"

	"github.com/moeghifar/darkhold/migrations"
	schemarepo "github.com/moeghifar/darkhold/module/content/repository/schema"
	schemasvc "github.com/moeghifar/darkhold/module/content/service/schema"
)

// schemaFS holds the content types Darkhold ships with. Embedded, so a built
// binary — or a host that vendored the module — carries them with no files on
// disk.
//
//go:embed schema/*.json
var schemaFS embed.FS

// Options configures an embedded Darkhold.
//
// It is empty today and that is deliberate: every field added here is a support
// burden forever, so a setting earns its place only once it cannot be defaulted
// or derived. The parameter exists so adding one later is not a breaking change
// for hosts.
type Options struct{}

// Darkhold is a wired instance bound to one database handle.
type Darkhold struct {
	db bun.IDB

	// Schemas manages content types.
	Schemas schemasvc.Service
}

// Migrations returns Darkhold's DDL registry, for a host to fold into its own
// bun migrator run. The returned registry is shared; do not mutate it.
func Migrations() (*migrate.Migrations, error) {
	return migrations.Registry()
}

// MigrationSQL returns the whole schema as one up file and one down file.
//
// For hosts that do not use bun's migrator: write these next to your own
// migrations and run them with whatever tool you already have. Statements are
// separated by `--bun:split`, which is a SQL comment everywhere else.
//
//	up, down, _ := darkhold.MigrationSQL()
//	os.WriteFile("migrations/00001_darkhold_up.sql", up, 0o644)
//	os.WriteFile("migrations/00001_darkhold_down.sql", down, 0o644)
func MigrationSQL() (up, down []byte, err error) {
	return migrations.SQL()
}

// BuiltinSchemas exposes the embedded content type documents, rooted so that
// each entry is "<key>.json".
func BuiltinSchemas() (fs.FS, error) {
	sub, err := fs.Sub(schemaFS, "schema")
	if err != nil {
		return nil, fmt.Errorf("darkhold: open embedded schemas: %w", err)
	}
	return sub, nil
}

// New wires Darkhold onto a database the caller owns.
func New(db *bun.DB, _ Options) (*Darkhold, error) {
	if db == nil {
		return nil, fmt.Errorf("darkhold: nil database handle")
	}
	return newOn(db), nil
}

// WithTx returns an instance whose writes run on tx.
//
// This is what lets a host compose Darkhold with its own tables atomically: open
// a transaction, write host rows and Darkhold objects through it, and roll back
// once to undo both. Without it Darkhold would be a separate database wearing a
// library's clothes.
func (d *Darkhold) WithTx(tx bun.IDB) *Darkhold {
	return newOn(tx)
}

func newOn(db bun.IDB) *Darkhold {
	return &Darkhold{
		db:      db,
		Schemas: schemasvc.New(schemarepo.New(db)),
	}
}

// SyncResult reports what registering one built-in content type did.
type SyncResult struct {
	Key     string
	Version int
	Outcome schemasvc.Outcome
}

// SyncSchemas registers every built-in content type through the schema service —
// the same write path the API uses.
//
// It is idempotent: a type whose stored body is byte-identical is left alone, so
// this is safe to call on every deploy. A type whose body differs has its
// version bumped in place.
//
// Registration deliberately does not go through an HTTP call: there is no admin
// user able to call the API before `users` exists, and a seed that only runs in
// one environment is drift.
func (d *Darkhold) SyncSchemas(ctx context.Context) ([]SyncResult, error) {
	fsys, err := BuiltinSchemas()
	if err != nil {
		return nil, err
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("darkhold: read embedded schemas: %w", err)
	}

	var out []SyncResult
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}

		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("darkhold: read %s: %w", e.Name(), err)
		}

		key := strings.TrimSuffix(path.Base(e.Name()), ".json")
		res, err := d.Schemas.Register(ctx, key, humanName(key), body)
		if err != nil {
			// Stop on the first failure rather than registering a partial set:
			// a half-synced registry is harder to reason about than none.
			return out, fmt.Errorf("darkhold: sync schema %q: %w", key, err)
		}

		out = append(out, SyncResult{
			Key:     res.Schema.Key,
			Version: res.Schema.Version,
			Outcome: res.Outcome,
		})
	}

	return out, nil
}

// humanName derives the display label from a content type key:
// "user_identities" -> "User Identities".
func humanName(key string) string {
	words := strings.Split(key, "_")
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}
