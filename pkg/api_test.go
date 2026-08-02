package darkhold_test

import (
	"context"
	"errors"
	"testing"

	"github.com/flexstack/uuid"
	"github.com/uptrace/bun"

	darkhold "github.com/moeghifar/darkhold/pkg"
)

// The layer-by-layer entry point: build the repository on a handle you own,
// then the service on the repository interface. This is the shape a host uses
// when it wants to substitute a piece rather than take the wired instance.
func TestBuildRepositoryThenService(t *testing.T) {
	db, ctx := migratedHost(t)

	repo := darkhold.NewSchemaRepository(db)
	svc := darkhold.NewSchemaService(repo)

	res, err := svc.Register(ctx, "article", "Article", []byte(`{"type":"object"}`))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if res.Outcome != darkhold.OutcomeCreated {
		t.Fatalf("got %s, want created", res.Outcome)
	}

	got, err := svc.GetByKey(ctx, "article")
	if err != nil {
		t.Fatalf("GetByKey: %v", err)
	}
	if got.Key != "article" || got.Version != 1 {
		t.Fatalf("got %s v%d, want article v1", got.Key, got.Version)
	}

	if _, err := svc.GetByKey(ctx, "nope"); !errors.Is(err, darkhold.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound — hosts match on the sentinel, not the message", err)
	}
}

// countingRepo is what a host would write to add caching, tracing, or metrics:
// it wraps the real repository and satisfies the same interface.
type countingRepo struct {
	darkhold.SchemaRepository
	reads int
}

func (c *countingRepo) GetByKey(ctx context.Context, key string) (darkhold.Schema, error) {
	c.reads++
	return c.SchemaRepository.GetByKey(ctx, key)
}

// The repository is a real seam, not a nominal one. If NewSchemaService took the
// concrete struct instead of the interface, this would not compile — and the
// extension story in the package docs would be fiction.
func TestRepositoryIsSubstitutable(t *testing.T) {
	db, ctx := migratedHost(t)

	wrapped := &countingRepo{SchemaRepository: darkhold.NewSchemaRepository(db)}
	svc := darkhold.NewSchemaService(wrapped)

	if _, err := svc.Register(ctx, "article", "Article", []byte(`{"type":"object"}`)); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, err := svc.GetByKey(ctx, "article"); err != nil {
		t.Fatalf("GetByKey: %v", err)
	}

	// Register looks the schema up before writing, GetByKey once more.
	if wrapped.reads != 2 {
		t.Fatalf("the wrapper saw %d reads, want 2 — calls are not routing through it", wrapped.reads)
	}
}

// A repository built on a transaction writes inside it. This is what lets a host
// compose Darkhold with its own tables atomically.
func TestRepositoryAcceptsATransaction(t *testing.T) {
	db, ctx := migratedHost(t)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}

	var idb bun.IDB = tx
	svc := darkhold.NewSchemaService(darkhold.NewSchemaRepository(idb))
	if _, err := svc.Register(ctx, "article", "Article", []byte(`{"type":"object"}`)); err != nil {
		t.Fatalf("Register in tx: %v", err)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	var rows int
	if err := db.NewRaw(`SELECT count(*) FROM darkhold_schemas`).Scan(ctx, &rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 0 {
		t.Fatalf("%d rows survived the rollback — the repository ignored the transaction", rows)
	}
}

// The escape hatch: query the row models directly when the service API is not
// enough. Reading this way is safe; writing bypasses validation and unique_key
// derivation.
func TestRowModelsAreQueryable(t *testing.T) {
	db, ctx := migratedHost(t)

	svc := darkhold.NewSchemaService(darkhold.NewSchemaRepository(db))
	if _, err := svc.Register(ctx, "article", "Article",
		[]byte(`{"type":"object","properties":{"slug":{"type":"string","x-unique":true}}}`)); err != nil {
		t.Fatalf("Register: %v", err)
	}

	var rows []darkhold.SchemaModel
	err := db.NewSelect().
		Model(&rows).
		Where("json_schema->'properties'->'slug'->>'x-unique' = ?", "true").
		Scan(ctx)
	if err != nil {
		t.Fatalf("host query: %v", err)
	}

	if len(rows) != 1 || rows[0].Key != "article" {
		t.Fatalf("got %d rows, want 1 for 'article'", len(rows))
	}
}

// ValidateSchema is step 5 of the manual-integration guide — the call hosts make
// instead of reimplementing validation. It needs no database.
func TestValidateSchema(t *testing.T) {
	valid := []string{
		`{"type":"object"}`,
		`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`,
		// x- annotations are unknown keywords to the validator and must be ignored.
		`{"type":"object","properties":{"slug":{"type":"string","x-unique":true,"x-index":true}}}`,
		// The users schema, with its allOf/if/then invariants.
		string(builtin(t, "users")),
	}
	for _, body := range valid {
		if err := darkhold.ValidateSchema([]byte(body)); err != nil {
			t.Errorf("valid schema rejected: %v\n%s", err, body)
		}
	}

	invalid := []struct{ name, body string }{
		{"empty", ``},
		{"whitespace only", "  \n\t "},
		{"truncated json", `{"type":"object"`},
		{"type is not a schema type", `{"type": 42}`},
		{"properties is not an object", `{"type":"object","properties":true}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := darkhold.ValidateSchema([]byte(tc.body)); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

// ValidatePayload is the other half: does an instance satisfy a content type?
func TestValidatePayload(t *testing.T) {
	schema := []byte(`{
		"type":"object",
		"required":["slug"],
		"additionalProperties":false,
		"properties":{"slug":{"type":"string"},"count":{"type":"integer"}}
	}`)

	if err := darkhold.ValidatePayload(schema, []byte(`{"slug":"a","count":3}`)); err != nil {
		t.Errorf("valid payload rejected: %v", err)
	}

	for _, bad := range []string{
		`{"count":3}`,              // missing required
		`{"slug":"a","extra":1}`,   // additionalProperties false
		`{"slug":1}`,               // wrong type
		`{"slug":"a","count":1.5}`, // 1.5 is not an integer
	} {
		if err := darkhold.ValidatePayload(schema, []byte(bad)); err == nil {
			t.Errorf("expected rejection for %s", bad)
		}
	}
}

func TestMigrationSQLIsCopyable(t *testing.T) {
	up, down, err := darkhold.MigrationSQL()
	if err != nil {
		t.Fatalf("MigrationSQL: %v", err)
	}
	if len(up) == 0 || len(down) == 0 {
		t.Fatal("MigrationSQL returned an empty file")
	}
}

// Aliases, not new named types: a value from the pkg surface must be usable
// wherever the internal type is expected, with no conversion.
func TestExportedTypesAreAliases(t *testing.T) {
	var (
		_ darkhold.Schema         = darkhold.Schema{Key: "users"}
		_ darkhold.ValueType      = darkhold.ValueString
		_ darkhold.Outcome        = darkhold.OutcomeCreated
		_ darkhold.IndexDirective = darkhold.IndexDirective{Path: "state"}
	)

	p := &darkhold.Projection{
		SchemaKey:  "users",
		Directives: []darkhold.IndexDirective{{Path: "slug", ValueType: darkhold.ValueString, IsUnique: true}},
	}

	key, err := darkhold.BuildUniqueKey(p, map[string]any{"slug": "hello"}, uuid.Nil)
	if err != nil {
		t.Fatalf("BuildUniqueKey: %v", err)
	}
	if key != "users:hello" {
		t.Fatalf("got %q, want %q", key, "users:hello")
	}
}
