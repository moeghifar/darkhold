// Package object is the repository for the objects table — schema-less content
// payloads, current state only.
package object

import (
	"time"

	"github.com/flexstack/uuid"
	"github.com/uptrace/bun"
)

// Model is a row of the objects table.
type Model struct {
	bun.BaseModel `bun:"table:darkhold_objects,alias:o"`

	ID        uuid.UUID `bun:"id,pk,type:uuid,default:gen_random_uuid()" json:"id"`
	SchemaKey string    `bun:"schema_key,notnull"                       json:"schema_key"`
	// UniqueKey is derived internal state, never accepted from a request body:
	// a caller that could set it could forge another object's identity.
	UniqueKey string         `bun:"unique_key,notnull"             json:"-"`
	Data      map[string]any `bun:"data,type:jsonb,notnull"        json:"data"`
	Status    string         `bun:"status,notnull,default:'draft'" json:"status"`
	Version   int            `bun:"version,notnull,default:1"      json:"version"`

	CreatedAt time.Time  `bun:"created_at,notnull,default:now()" json:"created_at"`
	UpdatedAt time.Time  `bun:"updated_at,notnull,default:now()" json:"updated_at"`
	DeletedAt *time.Time `bun:"deleted_at,soft_delete,nullzero"  json:"deleted_at,omitempty"`
}
