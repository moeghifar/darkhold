package schema_test

import (
	"context"
	"errors"
	"testing"

	"github.com/moeghifar/darkhold/module/content/entity"
	schemarepo "github.com/moeghifar/darkhold/module/content/repository/schema"
	schemasvc "github.com/moeghifar/darkhold/module/content/service/schema"
)

// fakeRepo is an in-memory stand-in. Mocking at the repository interface — not
// at the database — is what keeps this a unit test.
type fakeRepo struct {
	stored   map[string]entity.Schema
	creates  int
	updates  int
	failWith error
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{stored: map[string]entity.Schema{}}
}

func (f *fakeRepo) GetByKey(_ context.Context, key string) (entity.Schema, error) {
	if f.failWith != nil {
		return entity.Schema{}, f.failWith
	}
	s, ok := f.stored[key]
	if !ok {
		return entity.Schema{}, entity.ErrNotFound
	}
	return s, nil
}

func (f *fakeRepo) Create(_ context.Context, in entity.Schema) (entity.Schema, error) {
	f.creates++
	in.Version = 1
	f.stored[in.Key] = in
	return in, nil
}

func (f *fakeRepo) UpdateBody(_ context.Context, key string, body []byte) (entity.Schema, error) {
	f.updates++
	s := f.stored[key]
	s.JSONSchema = body
	s.Version++
	f.stored[key] = s
	return s, nil
}

func (f *fakeRepo) List(context.Context) ([]entity.Schema, error) {
	out := make([]entity.Schema, 0, len(f.stored))
	for _, s := range f.stored {
		out = append(out, s)
	}
	return out, nil
}

var _ schemarepo.Repository = (*fakeRepo)(nil)

const minimalSchema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`

func TestRegisterCreatesThenNoOpsThenBumps(t *testing.T) {
	repo := newFakeRepo()
	svc := schemasvc.New(repo)
	ctx := context.Background()

	res, err := svc.Register(ctx, "users", "Users", []byte(minimalSchema))
	if err != nil {
		t.Fatalf("first register: %v", err)
	}
	if res.Outcome != schemasvc.OutcomeCreated || res.Schema.Version != 1 {
		t.Fatalf("got %s at v%d, want created at v1", res.Outcome, res.Schema.Version)
	}

	// Byte-identical: this is what makes `schema sync` safe on every deploy.
	res, err = svc.Register(ctx, "users", "Users", []byte(minimalSchema))
	if err != nil {
		t.Fatalf("second register: %v", err)
	}
	if res.Outcome != schemasvc.OutcomeUnchanged || res.Schema.Version != 1 {
		t.Fatalf("got %s at v%d, want unchanged at v1", res.Outcome, res.Schema.Version)
	}
	if repo.updates != 0 {
		t.Errorf("an identical body triggered %d writes, want 0", repo.updates)
	}

	changed := `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["state"]}`
	res, err = svc.Register(ctx, "users", "Users", []byte(changed))
	if err != nil {
		t.Fatalf("third register: %v", err)
	}
	if res.Outcome != schemasvc.OutcomeUpdated || res.Schema.Version != 2 {
		t.Fatalf("got %s at v%d, want updated at v2", res.Outcome, res.Schema.Version)
	}

	if repo.creates != 1 {
		t.Errorf("repository saw %d creates, want 1", repo.creates)
	}
}

// A malformed content type must be rejected before anything is written.
// Discovered later, at the first object write, it is an incident with no
// obvious cause.
func TestRegisterRejectsInvalidSchemaWithoutWriting(t *testing.T) {
	repo := newFakeRepo()
	svc := schemasvc.New(repo)

	bad := []struct {
		name string
		body string
	}{
		{"not json", `{`},
		{"empty", ``},
		{"type is not a schema type", `{"type": 42}`},
		{"properties is not an object", `{"type":"object","properties":true}`},
	}

	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Register(context.Background(), "x", "X", []byte(tc.body)); err == nil {
				t.Fatal("expected registration to fail")
			}
		})
	}

	if repo.creates != 0 || repo.updates != 0 {
		t.Fatalf("invalid schemas caused %d creates and %d updates, want 0 and 0",
			repo.creates, repo.updates)
	}
}

func TestRegisterRejectsEmptyKey(t *testing.T) {
	svc := schemasvc.New(newFakeRepo())

	if _, err := svc.Register(context.Background(), "", "X", []byte(minimalSchema)); err == nil {
		t.Fatal("expected an empty key to be rejected")
	}
}

// A lookup failure must not be mistaken for "absent" and silently overwrite.
func TestRegisterPropagatesLookupFailure(t *testing.T) {
	repo := newFakeRepo()
	repo.failWith = errors.New("connection reset")
	svc := schemasvc.New(repo)

	_, err := svc.Register(context.Background(), "users", "Users", []byte(minimalSchema))
	if err == nil {
		t.Fatal("expected the lookup error to propagate")
	}
	if repo.creates != 0 {
		t.Errorf("a failed lookup still created %d rows", repo.creates)
	}
}

// Idempotent registration rests on the JSON encoder emitting object keys in
// sorted order. encoding/json guarantees it; goccy/go-json matches that by
// default but can be switched off with UnorderedMap(). If that ever changes,
// every `schema sync` starts bumping the version again — silently.
func TestRegisterIgnoresKeyOrderAndFormatting(t *testing.T) {
	repo := newFakeRepo()
	svc := schemasvc.New(repo)
	ctx := context.Background()

	original := `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object",` +
		`"properties":{"slug":{"type":"string","x-unique":true},"price":{"type":"number"}}}`

	// Same document: keys reordered at both levels, whitespace added.
	reordered := `{
		"properties": {
			"price": { "type": "number" },
			"slug":  { "x-unique": true, "type": "string" }
		},
		"type": "object",
		"$schema": "https://json-schema.org/draft/2020-12/schema"
	}`

	if _, err := svc.Register(ctx, "article", "Article", []byte(original)); err != nil {
		t.Fatalf("first register: %v", err)
	}

	res, err := svc.Register(ctx, "article", "Article", []byte(reordered))
	if err != nil {
		t.Fatalf("re-register: %v", err)
	}
	if res.Outcome != schemasvc.OutcomeUnchanged {
		t.Fatalf("got %s, want unchanged — key order and whitespace are not a schema change",
			res.Outcome)
	}
	if repo.updates != 0 {
		t.Errorf("reformatting triggered %d writes, want 0", repo.updates)
	}
}

// The inverse: a real change must still be detected through the same path.
func TestRegisterDetectsAChangedValue(t *testing.T) {
	repo := newFakeRepo()
	svc := schemasvc.New(repo)
	ctx := context.Background()

	base := `{"type":"object","properties":{"slug":{"type":"string","x-unique":true}}}`
	if _, err := svc.Register(ctx, "article", "Article", []byte(base)); err != nil {
		t.Fatalf("first register: %v", err)
	}

	// One annotation flipped. Nothing else differs.
	changed := `{"type":"object","properties":{"slug":{"type":"string","x-unique":false}}}`
	res, err := svc.Register(ctx, "article", "Article", []byte(changed))
	if err != nil {
		t.Fatalf("re-register: %v", err)
	}
	if res.Outcome != schemasvc.OutcomeUpdated {
		t.Fatalf("got %s, want updated — x-unique changed", res.Outcome)
	}
}

func TestValidateAcceptsXAnnotations(t *testing.T) {
	// The x- keywords are unknown to the validator and must be ignored by it —
	// they are read separately when compiling the projection.
	body := `{
		"$schema":"https://json-schema.org/draft/2020-12/schema",
		"type":"object",
		"properties":{
			"slug":{"type":"string","x-unique":true,"x-index":true},
			"author":{"type":"string","format":"uuid","x-ref":"users"},
			"title":{"type":"string","x-index":true,"x-index-type":"fulltext"}
		}
	}`

	if err := schemasvc.Validate([]byte(body)); err != nil {
		t.Fatalf("x- annotations should not fail validation: %v", err)
	}
}
