package darkhold

import (
	"github.com/uptrace/bun"

	"github.com/moeghifar/darkhold/module/content/entity"
	objectrepo "github.com/moeghifar/darkhold/module/content/repository/object"
	objectindexrepo "github.com/moeghifar/darkhold/module/content/repository/objectindex"
	schemarepo "github.com/moeghifar/darkhold/module/content/repository/schema"
	schemasvc "github.com/moeghifar/darkhold/module/content/service/schema"
)

// ---------------------------------------------------------------------------
// Domain types
// ---------------------------------------------------------------------------
//
// These are aliases (`=`), not new named types. A host can pass a
// darkhold.Schema straight into any internal API and back, and a future release
// that moves the definition breaks nothing here.

// Schema is a registered content type.
type Schema = entity.Schema

// ValueType selects which typed column of object_index a value lands in.
type ValueType = entity.ValueType

// The six index value types. Exactly one typed column is populated per row.
const (
	ValueString   = entity.ValueString
	ValueNumber   = entity.ValueNumber
	ValueBool     = entity.ValueBool
	ValueDatetime = entity.ValueDatetime
	ValueUUID     = entity.ValueUUID
	ValueFulltext = entity.ValueFulltext
)

// IndexDirective is one compiled instruction: which path to index, as which type.
type IndexDirective = entity.IndexDirective

// Projection is a schema compiled into the plan for indexing one content type.
type Projection = entity.Projection

// ErrNotFound is returned when a lookup resolves to nothing. Map it to 404.
//
// Compare with errors.Is, never by string.
var ErrNotFound = entity.ErrNotFound

// ---------------------------------------------------------------------------
// Row models
// ---------------------------------------------------------------------------
//
// The bun structs behind the three tables. They are exported so a host can
// write its own queries against Darkhold's storage when the service API is not
// enough:
//
//	var rows []darkhold.ObjectModel
//	db.NewSelect().Model(&rows).
//	    Where("schema_key = ?", "users").
//	    Where("data->>'state' = ?", "ACTIVE").
//	    Scan(ctx)
//
// This is the deliberate escape hatch. Reading through it is safe; writing
// through it bypasses validation, unique_key derivation and index sync, so
// prefer the services for writes.

// SchemaModel is a row of the schemas table.
type SchemaModel = schemarepo.Model

// ObjectModel is a row of the objects table.
type ObjectModel = objectrepo.Model

// IndexModel is a row of the object_index table.
type IndexModel = objectindexrepo.Model

// ---------------------------------------------------------------------------
// Contracts
// ---------------------------------------------------------------------------

// SchemaRepository is the persistence contract for content types. Implement it
// to substitute your own storage; NewSchemaService accepts any implementation.
type SchemaRepository = schemarepo.Repository

// SchemaService is the domain contract for content types.
type SchemaService = schemasvc.Service

// RegisterResult reports the effect of registering one content type.
type RegisterResult = schemasvc.Result

// Outcome reports what a Register call actually did.
type Outcome = schemasvc.Outcome

// The three possible outcomes of registering a content type.
const (
	// OutcomeCreated — the type did not exist and was registered at version 1.
	OutcomeCreated = schemasvc.OutcomeCreated
	// OutcomeUnchanged — the stored body is equivalent; nothing was written.
	OutcomeUnchanged = schemasvc.OutcomeUnchanged
	// OutcomeUpdated — the body differed and the version was bumped in place.
	OutcomeUpdated = schemasvc.OutcomeUpdated
)

// ---------------------------------------------------------------------------
// Constructors
// ---------------------------------------------------------------------------

// NewSchemaRepository builds the content type repository on a database handle
// the caller owns.
//
// It takes bun.IDB, not *bun.DB, so a host can pass a transaction and have
// Darkhold's writes participate in its own unit of work:
//
//	tx, _ := db.BeginTx(ctx, nil)
//	repo := darkhold.NewSchemaRepository(tx)
func NewSchemaRepository(db bun.IDB) SchemaRepository {
	return schemarepo.New(db)
}

// NewSchemaService builds the content type service on a repository.
//
// It takes the SchemaRepository interface, so the repository is substitutable —
// wrap NewSchemaRepository's result to add caching or tracing, or supply an
// implementation of your own.
func NewSchemaService(repo SchemaRepository) SchemaService {
	return schemasvc.New(repo)
}

// ---------------------------------------------------------------------------
// Validation
// ---------------------------------------------------------------------------

// ValidateSchema reports whether body is itself a valid JSON Schema
// (draft 2020-12). Darkhold's x- annotations are ignored by the validator.
func ValidateSchema(body []byte) error {
	return schemasvc.Validate(body)
}

// ValidatePayload checks a JSON payload against a content type's schema.
// Callers map its error to 422.
func ValidatePayload(schemaBody, payload []byte) error {
	return schemasvc.ValidateInstance(schemaBody, payload)
}

// BuildUniqueKey derives an object's natural key from the fields its schema
// marks x-unique, falling back to "<schema_key>:<id>" when it declares none.
//
// Exported because it is the one function that must agree everywhere: if a host
// derives keys differently from Darkhold, duplicate rows appear that no
// constraint rejects.
var BuildUniqueKey = entity.BuildUniqueKey

// Canonical renders a value in the single normalized form used for both unique
// keys and index rows.
var Canonical = entity.Canonical
