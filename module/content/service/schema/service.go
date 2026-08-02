package schema

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/moeghifar/darkhold/module/content/entity"
	schemarepo "github.com/moeghifar/darkhold/module/content/repository/schema"
)

type service struct {
	repo schemarepo.Repository
}

// New builds the schema service on the repository it depends on.
func New(repo schemarepo.Repository) Service {
	return &service{repo: repo}
}

// Register stores a content type.
//
//	absent                 -> insert at version 1
//	semantically identical -> no-op
//	different              -> bump version in place
//
// Comparison is semantic, not byte-for-byte, because it cannot be byte-for-byte:
// json_schema is a jsonb column, and Postgres normalizes whitespace, key order
// and duplicate keys on the way in. A stored schema never equals its source file
// as bytes, so a byte comparison would report every schema as changed and bump
// the version on every single sync.
func (s *service) Register(ctx context.Context, key, name string, body []byte) (Result, error) {
	if key == "" {
		return Result{}, fmt.Errorf("register schema: key is empty")
	}
	if err := Validate(body); err != nil {
		return Result{}, fmt.Errorf("register schema %q: %w", key, err)
	}

	current, err := s.repo.GetByKey(ctx, key)
	switch {
	case errors.Is(err, entity.ErrNotFound):
		created, err := s.repo.Create(ctx, entity.Schema{Key: key, Name: name, JSONSchema: body})
		if err != nil {
			return Result{}, fmt.Errorf("register schema %q: %w", key, err)
		}
		return Result{Schema: created, Outcome: OutcomeCreated}, nil

	case err != nil:
		return Result{}, fmt.Errorf("register schema %q: %w", key, err)
	}

	same, err := sameSchema(current.JSONSchema, body)
	if err != nil {
		return Result{}, fmt.Errorf("register schema %q: %w", key, err)
	}
	if same {
		return Result{Schema: current, Outcome: OutcomeUnchanged}, nil
	}

	updated, err := s.repo.UpdateBody(ctx, key, body)
	if err != nil {
		return Result{}, fmt.Errorf("register schema %q: %w", key, err)
	}
	return Result{Schema: updated, Outcome: OutcomeUpdated}, nil
}

func (s *service) GetByKey(ctx context.Context, key string) (entity.Schema, error) {
	sch, err := s.repo.GetByKey(ctx, key)
	if err != nil {
		return entity.Schema{}, fmt.Errorf("schemas.GetByKey: %w", err)
	}
	return sch, nil
}

func (s *service) List(ctx context.Context) ([]entity.Schema, error) {
	out, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("schemas.List: %w", err)
	}
	return out, nil
}

// sameSchema reports whether two schema documents mean the same thing.
//
// Both sides are decoded and re-encoded through the same path, which sorts
// object keys and drops formatting — the comparison Postgres' jsonb effectively
// performs, reproduced in Go so it does not need a database round-trip.
func sameSchema(stored, incoming []byte) (bool, error) {
	a, err := canonicalJSON(stored)
	if err != nil {
		return false, fmt.Errorf("stored schema: %w", err)
	}
	b, err := canonicalJSON(incoming)
	if err != nil {
		return false, fmt.Errorf("incoming schema: %w", err)
	}
	return bytes.Equal(a, b), nil
}

func canonicalJSON(raw []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}

	// encoding/json marshals map keys in sorted order, which is what makes this
	// canonical.
	out, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("re-encode: %w", err)
	}
	return out, nil
}

// Validate reports whether body is itself a valid JSON Schema.
//
// This runs before any write. A malformed content type rejected here is a
// failed command; discovered at the first object write, it is a production
// incident with no obvious cause.
//
// The x- annotations Darkhold reads (x-index, x-unique, x-ref) are unknown
// keywords to the validator and are ignored by it — they are read separately
// when compiling the projection.
func Validate(body []byte) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return errors.New("schema body is empty")
	}

	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("schema is not valid JSON: %w", err)
	}

	c := jsonschema.NewCompiler()
	// The URL is a compile-time identity only; nothing is fetched. UseLoader is
	// left at its default, so a $ref to a remote host fails to compile rather
	// than reaching out over the network at registration time.
	const loc = "darkhold://schema.json"
	if err := c.AddResource(loc, doc); err != nil {
		return fmt.Errorf("schema is not a valid JSON Schema: %w", err)
	}
	if _, err := c.Compile(loc); err != nil {
		return fmt.Errorf("schema is not a valid JSON Schema: %w", err)
	}

	return nil
}

// ValidateInstance checks a payload against a content type.
//
// It takes the payload as raw JSON rather than a decoded value on purpose: the
// validator needs numbers decoded as json.Number to tell 1 from 1.0 when
// checking "integer", and a caller who reached for encoding/json would get that
// wrong invisibly.
//
// Callers map its error to HTTP 422.
func ValidateInstance(schemaBody, payload []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaBody))
	if err != nil {
		return fmt.Errorf("schema is not valid JSON: %w", err)
	}

	c := jsonschema.NewCompiler()
	const loc = "darkhold://schema.json"
	if err := c.AddResource(loc, doc); err != nil {
		return fmt.Errorf("compile schema: %w", err)
	}
	compiled, err := c.Compile(loc)
	if err != nil {
		return fmt.Errorf("compile schema: %w", err)
	}

	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("payload is not valid JSON: %w", err)
	}

	if err := compiled.Validate(inst); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}
	return nil
}
