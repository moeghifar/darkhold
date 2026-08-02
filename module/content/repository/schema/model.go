// Package schema is the repository for the schemas table — the content type
// registry.
package schema

import (
	json "github.com/goccy/go-json"
	"time"

	"github.com/flexstack/uuid"
	"github.com/uptrace/bun"
)

// Model is a row of the schemas table.
type Model struct {
	bun.BaseModel `bun:"table:darkhold_schemas,alias:s"`

	ID  uuid.UUID `bun:"id,pk,type:uuid,default:gen_random_uuid()" json:"id"`
	Key string    `bun:"key,notnull"                              json:"key"`
	// Name is the human label for the type.
	Name string `bun:"name,notnull" json:"name"`
	// JSONSchema is stored and served verbatim as the form source for clients.
	//
	// json.RawMessage, not map[string]any: round-tripping through a map reorders
	// keys, drops formatting, and would break the byte-identity check that makes
	// schema registration idempotent.
	JSONSchema json.RawMessage `bun:"json_schema,type:jsonb,notnull" json:"json_schema"`
	Version    int             `bun:"version,notnull,default:1"     json:"version"`

	CreatedAt time.Time  `bun:"created_at,notnull,default:now()" json:"created_at"`
	UpdatedAt time.Time  `bun:"updated_at,notnull,default:now()" json:"updated_at"`
	DeletedAt *time.Time `bun:"deleted_at,soft_delete,nullzero"  json:"deleted_at,omitempty"`
}
