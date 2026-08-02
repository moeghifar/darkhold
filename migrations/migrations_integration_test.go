package migrations_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flexstack/uuid"
	"github.com/uptrace/bun"

	"github.com/moeghifar/darkhold/infra"
	"github.com/moeghifar/darkhold/internal/pgtest"
	"github.com/moeghifar/darkhold/migrations"
)

func migrated(t *testing.T) (*bun.DB, context.Context) {
	t.Helper()

	db := pgtest.DB(t)
	ctx := context.Background()

	if err := migrations.Up(ctx, db); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	return db, ctx
}

// The registry is built from an embed.FS, so a binary carries its DDL with no
// files on disk. If discovery ever fell back to reading the working directory,
// this would change the moment the test ran from elsewhere.
func TestRegistryIsEmbeddedAndComplete(t *testing.T) {
	reg, err := migrations.Registry()
	if err != nil {
		t.Fatalf("Registry: %v", err)
	}

	sorted := reg.Sorted()
	if len(sorted) != 1 {
		var names []string
		for _, m := range sorted {
			names = append(names, m.Name+"_"+m.Comment)
		}
		t.Fatalf("got %d migrations %v, want exactly 1 — the whole schema ships as "+
			"one up/down pair so a host can copy it", len(sorted), names)
	}

	if got := sorted[0].Name + "_" + sorted[0].Comment; got != migrations.Name {
		t.Errorf("migration name = %q, want %q", got, migrations.Name)
	}
}

// The copyable pair. A host that does not use bun's migrator writes these two
// files into its own migrations directory, so they must be readable without a
// database, a migrator, or any files on disk.
func TestSQLReturnsOneUpAndOneDownFile(t *testing.T) {
	up, down, err := migrations.SQL()
	if err != nil {
		t.Fatalf("SQL: %v", err)
	}

	for _, want := range []string{"CREATE TABLE darkhold_schemas", "CREATE TABLE darkhold_objects", "CREATE TABLE darkhold_object_index"} {
		if !strings.Contains(string(up), want) {
			t.Errorf("up file is missing %q", want)
		}
	}

	// Dropped in dependency order: object_index references objects, objects
	// references schemas. The reverse order fails on the foreign keys.
	dropOrder := []string{
		"DROP TABLE IF EXISTS darkhold_object_index",
		"DROP TABLE IF EXISTS darkhold_objects",
		"DROP TABLE IF EXISTS darkhold_schemas",
	}
	at := -1
	for _, stmt := range dropOrder {
		i := strings.Index(string(down), stmt)
		if i < 0 {
			t.Fatalf("down file is missing %q", stmt)
		}
		if i < at {
			t.Errorf("down file drops %q out of dependency order", stmt)
		}
		at = i
	}

	// The split markers are SQL comments, so another tool can run these as-is.
	if !strings.Contains(string(up), "--bun:split") {
		t.Error("up file has no statement separators")
	}
}

func TestMigrateCreatesTheThreeTables(t *testing.T) {
	db, ctx := migrated(t)

	for _, table := range []string{"darkhold_schemas", "darkhold_objects", "darkhold_object_index"} {
		var exists bool
		err := db.NewRaw(
			"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = ? AND table_name = ?)",
			pgtest.Schema(t), table,
		).Scan(ctx, &exists)
		if err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("table %s was not created", table)
		}
	}
}

// Index counts are asserted, not just presence: the guard is against a future
// "cleanup" dropping ix_darkhold_idx_uuid or ix_darkhold_idx_uuid_scoped as apparent duplicates,
// or turning uq_darkhold_objects_unique_key into a plain column constraint.
func TestIndexInventory(t *testing.T) {
	db, ctx := migrated(t)

	tests := []struct {
		table string
		want  []string
	}{
		{"darkhold_schemas", []string{"darkhold_schemas_key_key", "darkhold_schemas_pkey"}},
		{"darkhold_objects", []string{
			"darkhold_objects_pkey", "idx_darkhold_objects_data_gin",
			"idx_darkhold_objects_page", "uq_darkhold_objects_unique_key",
		}},
		{"darkhold_object_index", []string{
			"darkhold_object_index_pkey",
			"ix_darkhold_idx_bool", "ix_darkhold_idx_datetime", "ix_darkhold_idx_fulltext",
			"ix_darkhold_idx_number", "ix_darkhold_idx_object", "ix_darkhold_idx_string",
			"ix_darkhold_idx_uuid", "ix_darkhold_idx_uuid_scoped",
		}},
	}

	for _, tc := range tests {
		var got []string
		err := db.NewRaw(
			"SELECT indexname FROM pg_indexes WHERE schemaname = ? AND tablename = ? ORDER BY indexname",
			pgtest.Schema(t), tc.table,
		).Scan(ctx, &got)
		if err != nil {
			t.Fatalf("list indexes on %s: %v", tc.table, err)
		}

		if len(got) != len(tc.want) {
			t.Errorf("%s has %d indexes %v, want %d %v", tc.table, len(got), got, len(tc.want), tc.want)
			continue
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Errorf("%s index %d = %q, want %q", tc.table, i, got[i], tc.want[i])
			}
		}
	}
}

func TestPartialIndexPredicates(t *testing.T) {
	db, ctx := migrated(t)

	// Each of these is partial for a reason recorded in 01-data-model. A
	// non-partial uq_darkhold_objects_unique_key would stop a deleted user's email from
	// ever being re-registered; a non-partial GIN index would carry every row
	// in object_index for nothing.
	want := map[string]string{
		"uq_darkhold_objects_unique_key": "deleted_at IS NULL",
		"idx_darkhold_objects_page":      "deleted_at IS NULL",
		"ix_darkhold_idx_fulltext":       "type_fulltext IS NOT NULL",
		"ix_darkhold_idx_uuid":           "type_uuid IS NOT NULL",
	}

	for index, predicate := range want {
		var def string
		err := db.NewRaw(
			"SELECT indexdef FROM pg_indexes WHERE schemaname = ? AND indexname = ?",
			pgtest.Schema(t), index,
		).Scan(ctx, &def)
		if err != nil {
			t.Fatalf("read definition of %s: %v", index, err)
		}
		if !strings.Contains(def, "WHERE ("+predicate+")") {
			t.Errorf("%s is not partial on %q:\n  %s", index, predicate, def)
		}
	}
}

func TestUpDownUpLeavesNoResidue(t *testing.T) {
	db, ctx := migrated(t)

	if err := migrations.Rollback(ctx, db); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	var remaining int
	err := db.NewRaw(
		`SELECT count(*) FROM information_schema.tables
		 WHERE table_schema = ? AND table_name IN ('darkhold_schemas','darkhold_objects','darkhold_object_index')`,
		pgtest.Schema(t),
	).Scan(ctx, &remaining)
	if err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("%d tables survived rollback", remaining)
	}

	if err := migrations.Up(ctx, db); err != nil {
		t.Fatalf("re-apply: %v", err)
	}

	var indexes int
	err = db.NewRaw(
		`SELECT count(*) FROM pg_indexes WHERE schemaname = ?
		 AND tablename IN ('darkhold_schemas','darkhold_objects','darkhold_object_index')`,
		pgtest.Schema(t),
	).Scan(ctx, &indexes)
	if err != nil {
		t.Fatalf("count indexes: %v", err)
	}
	if want := 2 + 4 + 9; indexes != want {
		t.Fatalf("after up->down->up there are %d indexes, want %d", indexes, want)
	}
}

// schemas.key is the one non-partial unique constraint in the design: a foreign
// key cannot target a partial index. The consequence is intended — a
// soft-deleted content type's key is never reusable.
func TestSchemaKeyStaysReservedAfterSoftDelete(t *testing.T) {
	db, ctx := migrated(t)

	insert := `INSERT INTO darkhold_schemas (key, name, json_schema) VALUES (?, ?, ?::jsonb)`
	pgtest.MustExec(t, db, insert, "users", "Users", `{"type":"object"}`)

	_, err := db.ExecContext(ctx, insert, "users", "Users", `{"type":"object"}`)
	if !infra.IsUniqueViolation(err) {
		t.Fatalf("duplicate key: got %v, want a 23505 unique violation", err)
	}

	pgtest.MustExec(t, db, `UPDATE darkhold_schemas SET deleted_at = now() WHERE key = 'users'`)

	_, err = db.ExecContext(ctx, insert, "users", "Users", `{"type":"object"}`)
	if !infra.IsUniqueViolation(err) {
		t.Fatalf("after soft delete: got %v, want the key to stay reserved", err)
	}
}

func TestJSONSchemaRoundTripPreservesAnnotations(t *testing.T) {
	db, ctx := migrated(t)

	// jsonb normalizes whitespace and key order, so byte-identity is asserted on
	// the semantic content that matters: the x- annotations must survive.
	body := `{"type":"object","properties":{"slug":{"type":"string","x-unique":true,"x-index":true},"author":{"type":"string","format":"uuid","x-ref":"users"}}}`
	pgtest.MustExec(t, db,
		`INSERT INTO darkhold_schemas (key, name, json_schema) VALUES ('article','Article',?::jsonb)`, body)

	var unique, index bool
	var ref string
	err := db.NewRaw(`SELECT
			(json_schema->'properties'->'slug'->>'x-unique')::bool,
			(json_schema->'properties'->'slug'->>'x-index')::bool,
			json_schema->'properties'->'author'->>'x-ref'
		FROM darkhold_schemas WHERE key = 'article'`).Scan(ctx, &unique, &index, &ref)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}

	if !unique || !index || ref != "users" {
		t.Fatalf("annotations lost: x-unique=%v x-index=%v x-ref=%q", unique, index, ref)
	}
}

func TestObjectsRejectUnknownSchemaKey(t *testing.T) {
	db, ctx := migrated(t)

	_, err := db.ExecContext(ctx,
		`INSERT INTO darkhold_objects (schema_key, unique_key) VALUES ('ghost','ghost:1')`)
	if err == nil {
		t.Fatal("expected the foreign key to reject an unregistered schema_key")
	}
	if state := infra.SQLState(err); state != "23503" {
		t.Fatalf("got SQLSTATE %q (%v), want 23503 foreign_key_violation", state, err)
	}
}

// The partial predicate is what lets a deleted user's email be re-registered.
func TestObjectUniqueKeyIsFreedBySoftDelete(t *testing.T) {
	db, ctx := migrated(t)
	seedSchema(t, db, "users")

	insert := `INSERT INTO darkhold_objects (schema_key, unique_key) VALUES ('users', 'users:abc')`
	pgtest.MustExec(t, db, insert)

	_, err := db.ExecContext(ctx, insert)
	if !infra.IsUniqueViolation(err) {
		t.Fatalf("duplicate live key: got %v, want 23505", err)
	}
	if got := infra.UniqueConstraint(err); got != "uq_darkhold_objects_unique_key" {
		t.Errorf("violated constraint = %q, want uq_darkhold_objects_unique_key", got)
	}

	pgtest.MustExec(t, db, `UPDATE darkhold_objects SET deleted_at = now() WHERE unique_key = 'users:abc'`)

	if _, err := db.ExecContext(ctx, insert); err != nil {
		t.Fatalf("after soft delete the key should be reusable, got %v", err)
	}
}

// Uniqueness is enforced by the index, not by a check-then-insert. Twenty
// writers racing on the same key must produce exactly one winner.
func TestConcurrentDuplicateWritesProduceOneWinner(t *testing.T) {
	db, ctx := migrated(t)
	seedSchema(t, db, "users")

	const writers = 20
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
		conflicts int
		other     []error
	)

	wg.Add(writers)
	for i := 0; i < writers; i++ {
		go func() {
			defer wg.Done()

			_, err := db.ExecContext(ctx,
				`INSERT INTO darkhold_objects (schema_key, unique_key) VALUES ('users','users:race')`)

			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case infra.IsUniqueViolation(err):
				conflicts++
			default:
				other = append(other, err)
			}
		}()
	}
	wg.Wait()

	if len(other) > 0 {
		t.Fatalf("unexpected errors: %v", other)
	}
	if succeeded != 1 || conflicts != writers-1 {
		t.Fatalf("got %d successes and %d conflicts, want 1 and %d", succeeded, conflicts, writers-1)
	}
}

func TestObjectIndexRejectsUnknownObject(t *testing.T) {
	db, ctx := migrated(t)

	_, err := db.ExecContext(ctx,
		`INSERT INTO darkhold_object_index (object_id, schema_key, index_key, value_type, type_string)
		 VALUES (?, 'users', 'state', 'string', 'ACTIVE')`, uuid.Must(uuid.NewV4()))
	if err == nil {
		t.Fatal("expected the foreign key to reject an unknown object_id")
	}
	if state := infra.SQLState(err); state != "23503" {
		t.Fatalf("got SQLSTATE %q (%v), want 23503", state, err)
	}
}

func TestHardDeleteCascadesButSoftDeleteDoesNot(t *testing.T) {
	db, ctx := migrated(t)
	seedSchema(t, db, "users")

	id := seedObject(t, db, "users", "users:cascade")
	pgtest.MustExec(t, db,
		`INSERT INTO darkhold_object_index (object_id, schema_key, index_key, value_type, type_string)
		 VALUES (?, 'users', 'state', 'string', 'ACTIVE')`, id)

	// Soft delete leaves index rows behind: purging them is an app-side step in
	// M3, not a database behaviour.
	pgtest.MustExec(t, db, `UPDATE darkhold_objects SET deleted_at = now() WHERE id = ?`, id)
	if got := countIndexRows(t, db, ctx, id); got != 1 {
		t.Fatalf("after soft delete there are %d index rows, want 1 (purge is app-side)", got)
	}

	pgtest.MustExec(t, db, `DELETE FROM darkhold_objects WHERE id = ?`, id)
	if got := countIndexRows(t, db, ctx, id); got != 0 {
		t.Fatalf("after hard delete there are %d index rows, want 0 (ON DELETE CASCADE)", got)
	}
}

func TestTypedColumnsRoundTrip(t *testing.T) {
	db, ctx := migrated(t)
	seedSchema(t, db, "users")
	id := seedObject(t, db, "users", "users:types")

	t.Run("numeric keeps precision beyond float64", func(t *testing.T) {
		// NUMERIC, not double precision: a float64 would silently round this.
		const big = "12345678901234567890.123"
		pgtest.MustExec(t, db,
			`INSERT INTO darkhold_object_index (object_id, schema_key, index_key, value_type, type_number)
			 VALUES (?, 'users', 'big', 'number', ?::numeric)`, id, big)

		var got string
		err := db.NewRaw(
			`SELECT type_number::text FROM darkhold_object_index WHERE object_id = ? AND index_key = 'big'`, id,
		).Scan(ctx, &got)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if got != big {
			t.Fatalf("got %s, want %s", got, big)
		}
	})

	t.Run("datetime keeps the instant across offsets", func(t *testing.T) {
		pgtest.MustExec(t, db,
			`INSERT INTO darkhold_object_index (object_id, schema_key, index_key, value_type, type_datetime)
			 VALUES (?, 'users', 'at', 'datetime', ?::timestamptz)`, id, "2026-08-02T07:00:00+07:00")

		var got time.Time
		err := db.NewRaw(
			`SELECT type_datetime FROM darkhold_object_index WHERE object_id = ? AND index_key = 'at'`, id,
		).Scan(ctx, &got)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}

		want := time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC)
		if !got.UTC().Equal(want) {
			t.Fatalf("got %s, want the same instant as %s", got.UTC(), want)
		}
	})

	t.Run("fulltext matches through the tsvector column", func(t *testing.T) {
		pgtest.MustExec(t, db,
			`INSERT INTO darkhold_object_index (object_id, schema_key, index_key, value_type, type_fulltext)
			 VALUES (?, 'users', 'name', 'fulltext', to_tsvector('simple', ?))`, id, "M Ghiyast")

		var matches int
		err := db.NewRaw(
			`SELECT count(*) FROM darkhold_object_index
			 WHERE object_id = ? AND type_fulltext @@ to_tsquery('simple', 'ghiyast')`, id,
		).Scan(ctx, &matches)
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if matches != 1 {
			t.Fatalf("got %d matches, want 1", matches)
		}
	})

	t.Run("zero survives as a value, absent produces no row", func(t *testing.T) {
		pgtest.MustExec(t, db,
			`INSERT INTO darkhold_object_index (object_id, schema_key, index_key, value_type, type_number)
			 VALUES (?, 'users', 'failed_count', 'number', 0)`, id)

		var isNull bool
		err := db.NewRaw(
			`SELECT type_number IS NULL FROM darkhold_object_index
			 WHERE object_id = ? AND index_key = 'failed_count'`, id,
		).Scan(ctx, &isNull)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if isNull {
			t.Fatal("a stored 0 read back as NULL — absent and zero must stay distinguishable")
		}
	})
}

// The trailing `id DESC` on idx_darkhold_objects_page is what makes cursor pagination
// correct. Without it, rows sharing a created_at are dropped or repeated at page
// boundaries — which is precisely what a bulk insert produces.
func TestCursorPaginationOverIdenticalTimestamps(t *testing.T) {
	db, ctx := migrated(t)
	seedSchema(t, db, "users")

	const total = 1000
	values := make([]string, 0, total)
	args := make([]any, 0, total)
	for i := 0; i < total; i++ {
		values = append(values, "('users', ?, now())")
		args = append(args, fmt.Sprintf("users:page-%04d", i))
	}
	// One transaction, one now(): every row shares a created_at.
	pgtest.MustExec(t, db,
		`INSERT INTO darkhold_objects (schema_key, unique_key, created_at) VALUES `+strings.Join(values, ","),
		args...)

	seen := make(map[string]bool, total)
	var (
		cursorAt time.Time
		cursorID uuid.UUID
		pages    int
	)

	for {
		type row struct {
			ID        uuid.UUID `bun:"id"`
			CreatedAt time.Time `bun:"created_at"`
		}
		var batch []row

		q := db.NewSelect().
			ColumnExpr("id, created_at").
			TableExpr("darkhold_objects").
			Where("schema_key = ? AND deleted_at IS NULL", "users").
			OrderExpr("created_at DESC, id DESC").
			Limit(20)
		if pages > 0 {
			q = q.Where("(created_at, id) < (?, ?)", cursorAt, cursorID)
		}
		if err := q.Scan(ctx, &batch); err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		if len(batch) == 0 {
			break
		}

		for _, r := range batch {
			if seen[r.ID.String()] {
				t.Fatalf("object %s returned twice — the page boundary repeated a row", r.ID)
			}
			seen[r.ID.String()] = true
		}

		last := batch[len(batch)-1]
		cursorAt, cursorID = last.CreatedAt, last.ID
		pages++

		if pages > total {
			t.Fatal("pagination did not terminate")
		}
	}

	if len(seen) != total {
		t.Fatalf("paged through %d distinct objects, want %d — rows were skipped", len(seen), total)
	}
}

func TestListingQueryUsesThePageIndex(t *testing.T) {
	db, ctx := migrated(t)
	seedSchema(t, db, "users")

	const total = 2000
	values := make([]string, 0, total)
	args := make([]any, 0, total)
	for i := 0; i < total; i++ {
		values = append(values, "('users', ?)")
		args = append(args, fmt.Sprintf("users:plan-%04d", i))
	}
	pgtest.MustExec(t, db,
		`INSERT INTO darkhold_objects (schema_key, unique_key) VALUES `+strings.Join(values, ","), args...)
	pgtest.MustExec(t, db, `ANALYZE darkhold_objects`)

	plan := explain(t, db, ctx,
		`SELECT id FROM darkhold_objects WHERE schema_key = 'users' AND deleted_at IS NULL
		 ORDER BY created_at DESC, id DESC LIMIT 20`)

	if !strings.Contains(plan, "idx_darkhold_objects_page") {
		t.Errorf("listing did not use idx_darkhold_objects_page:\n%s", plan)
	}
	// A Sort node means the index order was not usable — which is what happens
	// if the trailing id DESC is dropped.
	if strings.Contains(plan, "Sort") {
		t.Errorf("listing needed a sort; the index order was not used:\n%s", plan)
	}
}

func TestRelationLookupUsesAUUIDIndex(t *testing.T) {
	db, ctx := migrated(t)
	seedSchema(t, db, "users")

	// Each row points at a different owner. Pointing them all at one owner would
	// make the lookup return the whole table, where a seq scan is the correct
	// plan and this test would be asserting the planner is wrong.
	const total = 2000
	owner := uuid.Must(uuid.NewV4())
	for i := 0; i < total; i++ {
		id := seedObject(t, db, "users", fmt.Sprintf("users:rel-%04d", i))

		target := uuid.Must(uuid.NewV4())
		if i == 0 {
			target = owner
		}
		pgtest.MustExec(t, db,
			`INSERT INTO darkhold_object_index (object_id, schema_key, index_key, value_type, type_uuid)
			 VALUES (?, 'users', 'user_id', 'uuid', ?)`, id, target)
	}
	pgtest.MustExec(t, db, `ANALYZE darkhold_object_index`)

	unscoped := explain(t, db, ctx,
		`SELECT object_id FROM darkhold_object_index WHERE index_key = 'user_id' AND type_uuid = '`+owner.String()+`'`)
	if !strings.Contains(unscoped, "ix_darkhold_idx_uuid") {
		t.Errorf("unscoped relation lookup used no uuid index:\n%s", unscoped)
	}

	scoped := explain(t, db, ctx,
		`SELECT object_id FROM darkhold_object_index
		 WHERE schema_key = 'users' AND index_key = 'user_id' AND type_uuid = '`+owner.String()+`'`)
	if !strings.Contains(scoped, "ix_darkhold_idx_uuid") {
		t.Errorf("scoped relation lookup used no uuid index:\n%s", scoped)
	}
}

func explain(t *testing.T, db *bun.DB, ctx context.Context, query string) string {
	t.Helper()

	var lines []string
	if err := db.NewRaw("EXPLAIN "+query).Scan(ctx, &lines); err != nil {
		t.Fatalf("explain: %v", err)
	}
	return strings.Join(lines, "\n")
}

func seedSchema(t *testing.T, db bun.IDB, key string) {
	t.Helper()
	pgtest.MustExec(t, db,
		`INSERT INTO darkhold_schemas (key, name, json_schema) VALUES (?, ?, '{"type":"object"}'::jsonb)`,
		key, key)
}

func seedObject(t *testing.T, db bun.IDB, schemaKey, uniqueKey string) uuid.UUID {
	t.Helper()

	var id uuid.UUID
	err := db.NewRaw(
		`INSERT INTO darkhold_objects (schema_key, unique_key) VALUES (?, ?) RETURNING id`,
		schemaKey, uniqueKey,
	).Scan(context.Background(), &id)
	if err != nil {
		t.Fatalf("seed object %s: %v", uniqueKey, err)
	}
	return id
}

func countIndexRows(t *testing.T, db *bun.DB, ctx context.Context, objectID uuid.UUID) int {
	t.Helper()

	var n int
	if err := db.NewRaw(`SELECT count(*) FROM darkhold_object_index WHERE object_id = ?`, objectID).Scan(ctx, &n); err != nil {
		t.Fatalf("count index rows: %v", err)
	}
	return n
}
