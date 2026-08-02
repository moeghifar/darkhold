// Package objectindex is the repository for the object_index table — the typed,
// columnar universal index that makes schema-less fields queryable.
package objectindex

import (
	"time"

	"github.com/flexstack/uuid"
	"github.com/uptrace/bun"

	"github.com/moeghifar/darkhold/module/content/entity"
)

// Model is a row of the object_index table. One object produces N of these, one
// per indexed field path.
//
// Every value column is a pointer, deliberately. Exactly one is non-nil per row,
// and the difference between absent and zero is load-bearing: failed_count = 0
// must produce a row with TypeNumber pointing at 0, while an absent field must
// produce no row at all. A plain float64 cannot express that — and it is exactly
// what makes ne/nin compile correctly to NOT EXISTS.
//
// There is no IsUnique field. Uniqueness lives on objects.unique_key; notes
// mentioning an is_unique column or uq_idx_* indexes predate that decision.
type Model struct {
	bun.BaseModel `bun:"table:darkhold_object_index,alias:i"`

	ID        int64            `bun:"id,pk,autoincrement"`
	ObjectID  uuid.UUID        `bun:"object_id,type:uuid,notnull"`
	SchemaKey string           `bun:"schema_key,notnull"`
	IndexKey  string           `bun:"index_key,notnull"`
	ValueType entity.ValueType `bun:"value_type,notnull"`

	TypeString   *string    `bun:"type_string"`
	TypeNumber   *float64   `bun:"type_number"`
	TypeBool     *bool      `bun:"type_bool"`
	TypeDatetime *time.Time `bun:"type_datetime"`
	TypeUUID     *uuid.UUID `bun:"type_uuid"`
	// TypeFulltext is a tsvector. Go has no tsvector type, so the conversion
	// happens in SQL — to_tsvector('simple', ?) — which means fulltext rows
	// cannot ride the same bulk insert as the other five types.
	TypeFulltext *string `bun:"type_fulltext,type:tsvector"`
}
