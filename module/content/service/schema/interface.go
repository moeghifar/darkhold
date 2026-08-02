// Package schema is the domain service for content types: registering them,
// validating that a schema is itself a valid JSON Schema, and reading them back.
package schema

import (
	"context"

	"github.com/moeghifar/darkhold/module/content/entity"
)

// Outcome reports what a Register call actually did.
type Outcome string

const (
	// OutcomeCreated — the content type did not exist and was registered at
	// version 1.
	OutcomeCreated Outcome = "created"
	// OutcomeUnchanged — the stored body is byte-identical. This is what makes
	// registration idempotent and safe to run on every deploy.
	OutcomeUnchanged Outcome = "unchanged"
	// OutcomeUpdated — the body differed and the version was bumped in place.
	OutcomeUpdated Outcome = "updated"
)

// Result describes the effect of registering one content type.
type Result struct {
	Schema  entity.Schema
	Outcome Outcome
}

// Service is the contract this layer exposes upward.
type Service interface {
	// Register stores a content type, creating it, leaving it alone, or bumping
	// its version depending on whether the body differs from what is stored.
	Register(ctx context.Context, key, name string, body []byte) (Result, error)
	// GetByKey returns a registered content type, or entity.ErrNotFound.
	GetByKey(ctx context.Context, key string) (entity.Schema, error)
	// List returns every registered content type.
	List(ctx context.Context) ([]entity.Schema, error)
}
