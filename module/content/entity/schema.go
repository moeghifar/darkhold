package entity

import (
	"errors"
	json "github.com/goccy/go-json"
	"time"

	"github.com/flexstack/uuid"
)

// ErrNotFound is returned when a lookup resolves to nothing. Callers map it to
// HTTP 404.
var ErrNotFound = errors.New("not found")

// Schema is a registered content type.
type Schema struct {
	ID   uuid.UUID
	Key  string
	Name string
	// JSONSchema is the draft 2020-12 document, held verbatim. It is the single
	// source of truth for structure, validation, form rendering, indexing,
	// uniqueness and relations.
	JSONSchema json.RawMessage
	// Version is bumped in place when the schema body changes. It keys the
	// projection cache.
	Version   int
	CreatedAt time.Time
	UpdatedAt time.Time
}
