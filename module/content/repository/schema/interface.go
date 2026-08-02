package schema

import (
	"context"

	"github.com/moeghifar/darkhold/module/content/entity"
)

// Repository is the contract this layer exposes upward to the service layer.
// The service depends on this interface, never on the concrete struct.
type Repository interface {
	// GetByKey returns the live schema registered under key, or
	// entity.ErrNotFound.
	GetByKey(ctx context.Context, key string) (entity.Schema, error)
	// Create registers a new content type at version 1.
	Create(ctx context.Context, in entity.Schema) (entity.Schema, error)
	// UpdateBody replaces the schema body and bumps the version in place.
	UpdateBody(ctx context.Context, key string, body []byte) (entity.Schema, error)
	// List returns every live schema, ordered by key.
	List(ctx context.Context) ([]entity.Schema, error)
}
