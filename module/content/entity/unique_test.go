package entity

import (
	json "github.com/goccy/go-json"
	"testing"

	"github.com/flexstack/uuid"
)

func TestBuildUniqueKeyFallsBackToID(t *testing.T) {
	id := uuid.Must(uuid.FromString("11111111-2222-3333-4444-555555555555"))
	p := &Projection{SchemaKey: "users", Version: 1}

	got, err := BuildUniqueKey(p, map[string]any{"state": "ACTIVE"}, id)
	if err != nil {
		t.Fatalf("BuildUniqueKey: %v", err)
	}

	want := "users:11111111-2222-3333-4444-555555555555"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildUniqueKeyRetainsEmptySegmentForAbsentField(t *testing.T) {
	id := uuid.Must(uuid.FromString("11111111-2222-3333-4444-555555555555"))
	p := &Projection{
		SchemaKey: "user_credentials",
		Directives: []IndexDirective{
			{Path: "kind", ValueType: ValueString, IsUnique: true},
			{Path: "provider", ValueType: ValueString, IsUnique: true},
			{Path: "subject", ValueType: ValueString, IsUnique: true},
		},
	}

	data := map[string]any{"kind": "PASSWORD", "subject": id.String()}

	got, err := BuildUniqueKey(p, data, id)
	if err != nil {
		t.Fatalf("BuildUniqueKey: %v", err)
	}

	want := "user_credentials:PASSWORD||11111111-2222-3333-4444-555555555555"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildUniqueKeyOrderIsStable(t *testing.T) {
	id := uuid.Must(uuid.NewV4())
	p := &Projection{
		SchemaKey: "user_credentials",
		Directives: []IndexDirective{
			{Path: "kind", ValueType: ValueString, IsUnique: true},
			{Path: "provider", ValueType: ValueString, IsUnique: true},
			{Path: "subject", ValueType: ValueString, IsUnique: true},
			{Path: "created_at", ValueType: ValueDatetime},
		},
	}
	data := map[string]any{"kind": "OIDC", "provider": "google", "subject": "1085"}

	first, err := BuildUniqueKey(p, data, id)
	if err != nil {
		t.Fatalf("BuildUniqueKey: %v", err)
	}

	// Map iteration order is randomized per range in Go, so a builder that read
	// from a map instead of the directive slice would drift across calls.
	for i := 0; i < 50; i++ {
		got, err := BuildUniqueKey(p, data, id)
		if err != nil {
			t.Fatalf("BuildUniqueKey: %v", err)
		}
		if got != first {
			t.Fatalf("call %d produced %q, first call produced %q", i, got, first)
		}
	}

	if want := "user_credentials:OIDC|google|1085"; first != want {
		t.Fatalf("got %q, want %q", first, want)
	}
}

func TestBuildUniqueKeyIgnoresNonUniqueDirectives(t *testing.T) {
	id := uuid.Must(uuid.NewV4())
	p := &Projection{
		SchemaKey: "article",
		Directives: []IndexDirective{
			{Path: "title", ValueType: ValueFulltext},
			{Path: "slug", ValueType: ValueString, IsUnique: true},
			{Path: "price", ValueType: ValueNumber},
		},
	}

	got, err := BuildUniqueKey(p, map[string]any{"slug": "hello-world", "price": 4.0}, id)
	if err != nil {
		t.Fatalf("BuildUniqueKey: %v", err)
	}
	if want := "article:hello-world"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// Each pair must collapse to one string. If it does not, two writes that mean
// the same thing produce different unique_keys and the constraint never fires.
func TestCanonicalCollapsesEquivalentValues(t *testing.T) {
	tests := []struct {
		name string
		typ  ValueType
		a, b any
		want string
	}{
		{"integer and float", ValueNumber, 100, 100.0, "100"},
		{"json.Number and float", ValueNumber, json.Number("100.0"), float64(100), "100"},
		{"trailing zeros", ValueNumber, 1.50, 1.5, "1.5"},
		{"uuid case", ValueUUID,
			"AB1B48DA-0000-4000-8000-000000000001",
			"ab1b48da-0000-4000-8000-000000000001",
			"ab1b48da-0000-4000-8000-000000000001"},
		{"malformed uuid still lowercases", ValueUUID, "AB-12", "ab-12", "ab-12"},
		{"datetime offset", ValueDatetime,
			"2026-08-02T07:00:00+07:00",
			"2026-08-02T00:00:00Z",
			"2026-08-02T00:00:00.000000Z"},
		{"datetime sub-microsecond truncation", ValueDatetime,
			"2026-08-02T00:00:00.000000499Z",
			"2026-08-02T00:00:00Z",
			"2026-08-02T00:00:00.000000Z"},
		{"bool", ValueBool, true, true, "true"},
		{"string is left alone", ValueString, "User@x.com", "User@x.com", "User@x.com"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotA, err := Canonical(tc.a, tc.typ)
			if err != nil {
				t.Fatalf("Canonical(%v): %v", tc.a, err)
			}
			gotB, err := Canonical(tc.b, tc.typ)
			if err != nil {
				t.Fatalf("Canonical(%v): %v", tc.b, err)
			}

			if gotA != gotB {
				t.Fatalf("pair disagreed: %q vs %q", gotA, gotB)
			}
			if gotA != tc.want {
				t.Fatalf("got %q, want %q", gotA, tc.want)
			}
		})
	}
}

func TestCanonicalDistinguishesDifferentValues(t *testing.T) {
	// The inverse guard: over-eager normalization that collapses distinct
	// values would merge two real accounts into one.
	pairs := []struct {
		typ  ValueType
		a, b any
	}{
		{ValueString, "user@x.com", "User@x.com"},
		{ValueNumber, 100, 100.5},
		{ValueBool, true, false},
		{ValueDatetime, "2026-08-02T00:00:00Z", "2026-08-02T00:00:01Z"},
	}

	for _, p := range pairs {
		a, err := Canonical(p.a, p.typ)
		if err != nil {
			t.Fatalf("Canonical(%v): %v", p.a, err)
		}
		b, err := Canonical(p.b, p.typ)
		if err != nil {
			t.Fatalf("Canonical(%v): %v", p.b, err)
		}
		if a == b {
			t.Fatalf("%v and %v both canonicalized to %q", p.a, p.b, a)
		}
	}
}

// uuid.DefaultFormat is a mutable package-level global: setting it to base58
// changes Format() and MarshalText() for the whole process. Canonical must be
// immune, because unique_key values already written to the database were built
// with the canonical form — if the builder followed the global, existing rows
// would stop colliding and uniqueness would silently switch off.
func TestCanonicalIgnoresTheGlobalUUIDFormat(t *testing.T) {
	const id = "ab1b48da-0000-4000-8000-000000000001"

	before, err := Canonical(id, ValueUUID)
	if err != nil {
		t.Fatalf("Canonical: %v", err)
	}

	original := uuid.DefaultFormat
	t.Cleanup(func() { uuid.DefaultFormat = original })
	uuid.DefaultFormat = uuid.FormatBase58

	after, err := Canonical(id, ValueUUID)
	if err != nil {
		t.Fatalf("Canonical after format change: %v", err)
	}

	if after != before {
		t.Fatalf("the global format changed canonicalization: %q -> %q", before, after)
	}
	if after != id {
		t.Fatalf("got %q, want the canonical RFC-4122 form %q", after, id)
	}
}

func TestCanonicalRejectsFulltext(t *testing.T) {
	if _, err := Canonical("anything", ValueFulltext); err == nil {
		t.Fatal("expected an error: fulltext is never valid in a unique key")
	}
}

func TestCanonicalNilIsEmpty(t *testing.T) {
	for _, typ := range []ValueType{ValueString, ValueNumber, ValueBool, ValueDatetime, ValueUUID} {
		got, err := Canonical(nil, typ)
		if err != nil {
			t.Fatalf("Canonical(nil, %s): %v", typ, err)
		}
		if got != "" {
			t.Fatalf("Canonical(nil, %s) = %q, want empty", typ, got)
		}
	}
}

func TestCanonicalRejectsWrongGoType(t *testing.T) {
	if _, err := Canonical("not-a-number", ValueNumber); err == nil {
		t.Fatal("expected an error for a string in a number field")
	}
	if _, err := Canonical(42, ValueString); err == nil {
		t.Fatal("expected an error for an int in a string field")
	}
	if _, err := Canonical("2026-13-45", ValueDatetime); err == nil {
		t.Fatal("expected an error for an unparseable datetime")
	}
}

func TestResolvePath(t *testing.T) {
	data := map[string]any{
		"state": "ACTIVE",
		"lockout": map[string]any{
			"failed_count": 0.0,
			"locked_until": nil,
		},
	}

	tests := []struct {
		path      string
		want      any
		wantFound bool
	}{
		{"state", "ACTIVE", true},
		{"lockout.failed_count", 0.0, true},
		{"lockout.locked_until", nil, false},
		{"lockout.missing", nil, false},
		{"missing.deep.path", nil, false},
		{"state.nested", nil, false},
		{"", nil, false},
	}

	for _, tc := range tests {
		got, found := ResolvePath(data, tc.path)
		if found != tc.wantFound {
			t.Fatalf("ResolvePath(%q) found = %v, want %v", tc.path, found, tc.wantFound)
		}
		if found && got != tc.want {
			t.Fatalf("ResolvePath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// A zero is a real value and must survive as one; only absence is empty.
func TestBuildUniqueKeyDistinguishesZeroFromAbsent(t *testing.T) {
	id := uuid.Must(uuid.NewV4())
	p := &Projection{
		SchemaKey:  "t",
		Directives: []IndexDirective{{Path: "n", ValueType: ValueNumber, IsUnique: true}},
	}

	zero, err := BuildUniqueKey(p, map[string]any{"n": 0.0}, id)
	if err != nil {
		t.Fatalf("BuildUniqueKey: %v", err)
	}
	absent, err := BuildUniqueKey(p, map[string]any{}, id)
	if err != nil {
		t.Fatalf("BuildUniqueKey: %v", err)
	}

	if zero == absent {
		t.Fatalf("zero and absent both produced %q", zero)
	}
	if zero != "t:0" {
		t.Fatalf("zero produced %q, want %q", zero, "t:0")
	}
}
