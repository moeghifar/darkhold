// Package entity holds Darkhold's pure domain types.
//
// It imports no other package in this module. Repository and service layers map
// into these types; entity never maps out. That rule is what keeps the import
// graph acyclic.
package entity

// ValueType selects which typed column of object_index a value lands in.
// Exactly one column is populated per row.
type ValueType string

const (
	ValueString   ValueType = "string"
	ValueNumber   ValueType = "number"
	ValueBool     ValueType = "bool"
	ValueDatetime ValueType = "datetime"
	ValueUUID     ValueType = "uuid"
	ValueFulltext ValueType = "fulltext"
)

// Valid reports whether t is one of the six known types.
func (t ValueType) Valid() bool {
	switch t {
	case ValueString, ValueNumber, ValueBool, ValueDatetime, ValueUUID, ValueFulltext:
		return true
	default:
		return false
	}
}

// IndexDirective is one compiled instruction: which path to index, as which
// type. Produced by compiling a schema's x- annotations.
type IndexDirective struct {
	// Path is the dotted JSON path of the field: "price", "meta.slug",
	// "lockout.failed_count".
	Path string
	// ValueType selects the typed column.
	ValueType ValueType
	// IsUnique means this field contributes to the object's unique_key.
	IsUnique bool
	// Ref is the target schema_key for relations, "" when not a relation.
	Ref string
	// IsArray means the field holds N values and emits one index row each.
	IsArray bool
}

// Projection is a schema compiled into the plan for indexing one content type.
// Cached per (SchemaKey, Version).
type Projection struct {
	SchemaKey  string
	Version    int
	Directives []IndexDirective
}

// UniqueDirectives returns the x-unique directives in schema declaration order.
//
// Order is load-bearing: it fixes the segment order of unique_key, and a key
// built in a different order than the one already stored would not collide with
// it — silently disabling the constraint rather than failing loudly.
func (p *Projection) UniqueDirectives() []IndexDirective {
	if p == nil {
		return nil
	}

	var out []IndexDirective
	for _, d := range p.Directives {
		if d.IsUnique {
			out = append(out, d)
		}
	}
	return out
}
