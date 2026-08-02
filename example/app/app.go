// Package app is the example host application.
//
// It is an ordinary Go application that happens to embed Darkhold: it owns its
// own database handle, its own table, and its own domain logic, and it uses
// Darkhold for content types and their validation.
package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/uptrace/bun"

	darkhold "github.com/moeghifar/darkhold/pkg"
)

// App is the host application.
type App struct {
	db bun.IDB

	// schemas is Darkhold's content type service, built layer by layer below so
	// the repository can be wrapped.
	schemas darkhold.SchemaService
}

// New wires the application onto a database the caller owns.
//
// Note the two steps: a repository over the handle, then a service over the
// repository *interface*. That second step is the extension point — the service
// cannot tell a wrapped repository from the real one.
func New(db bun.IDB) *App {
	repo := darkhold.NewSchemaRepository(db)

	// A host-owned decorator. Everything Darkhold reads is logged, without
	// forking Darkhold or asking it for a hook.
	traced := &tracingRepository{SchemaRepository: repo}

	return &App{
		db:      db,
		schemas: darkhold.NewSchemaService(traced),
	}
}

// tracingRepository logs every content type read. It embeds the interface, so it
// only overrides what it cares about and forwards the rest.
type tracingRepository struct {
	darkhold.SchemaRepository
}

func (r *tracingRepository) GetByKey(ctx context.Context, key string) (darkhold.Schema, error) {
	slog.Debug("schema lookup", "key", key)
	return r.SchemaRepository.GetByKey(ctx, key)
}

// InvoiceType is the content type this application defines. Darkhold ships
// `users`; everything else is the host's to declare.
//
// x-unique makes `reference` a database-enforced natural key; x-index makes
// status and issued_at queryable once the indexer lands.
const InvoiceType = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["reference", "amount", "status"],
  "additionalProperties": false,
  "properties": {
    "reference": { "type": "string", "pattern": "^INV-[0-9]{4}$", "x-unique": true },
    "amount":    { "type": "number", "minimum": 0, "x-index": true },
    "status":    { "type": "string", "enum": ["draft", "issued", "paid"], "x-index": true },
    "issued_at": { "type": ["string", "null"], "format": "date-time", "x-index": true },
    "notes":     { "type": "string" }
  }
}`

// RegisterInvoiceType declares the host's own content type.
//
// Registration is idempotent: an unchanged body is a no-op, a changed one bumps
// the version. Calling this on every boot is the intended usage.
func (a *App) RegisterInvoiceType(ctx context.Context) (darkhold.RegisterResult, error) {
	res, err := a.schemas.Register(ctx, "invoice", "Invoice", []byte(InvoiceType))
	if err != nil {
		return darkhold.RegisterResult{}, fmt.Errorf("register invoice type: %w", err)
	}
	return res, nil
}

// ValidateInvoice checks a payload against the registered type.
//
// The schema is read back from the database rather than from the constant
// above: what validates a payload must be what is actually registered, or
// validation drifts from storage the first time someone edits one and not the
// other.
func (a *App) ValidateInvoice(ctx context.Context, payload []byte) error {
	schema, err := a.schemas.GetByKey(ctx, "invoice")
	if err != nil {
		return fmt.Errorf("load invoice type: %w", err)
	}

	if err := darkhold.ValidatePayload(schema.JSONSchema, payload); err != nil {
		// Map to HTTP 422 in a real handler.
		return fmt.Errorf("invalid invoice: %w", err)
	}
	return nil
}

// Invoice is a row of the host's own table.
type Invoice struct {
	bun.BaseModel `bun:"table:host_invoices,alias:hi"`

	ID        int64   `bun:"id,pk,autoincrement"`
	Reference string  `bun:"reference,notnull"`
	Amount    float64 `bun:"amount,notnull"`
}

// RecordInvoice writes a host row and a Darkhold content type in one
// transaction.
//
// This is the composition that matters: WithTx binds Darkhold's services to the
// caller's transaction, so either both writes land or neither does. Without it,
// a failure here would leave the host's table and Darkhold's disagreeing.
func (a *App) RecordInvoice(ctx context.Context, ref string, amount float64) error {
	db, ok := a.db.(*bun.DB)
	if !ok {
		return fmt.Errorf("RecordInvoice needs a *bun.DB to open a transaction")
	}

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().
			Model(&Invoice{Reference: ref, Amount: amount}).
			Exec(ctx); err != nil {
			return fmt.Errorf("insert invoice: %w", err)
		}

		// Darkhold, writing through the same transaction.
		repo := darkhold.NewSchemaRepository(tx)
		svc := darkhold.NewSchemaService(repo)
		if _, err := svc.Register(ctx, "invoice", "Invoice", []byte(InvoiceType)); err != nil {
			return fmt.Errorf("touch invoice type: %w", err)
		}

		return nil
	})
}

// ContentTypes lists everything registered, host-defined and built-in alike.
func (a *App) ContentTypes(ctx context.Context) ([]darkhold.Schema, error) {
	out, err := a.schemas.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list content types: %w", err)
	}
	return out, nil
}

// UniqueFieldTypes queries Darkhold's storage directly, through the exported row
// model, to find every content type declaring an x-unique field.
//
// The escape hatch for what the service API does not cover. Reading this way is
// safe; writing through it would bypass validation and unique_key derivation.
func (a *App) UniqueFieldTypes(ctx context.Context) ([]string, error) {
	var rows []darkhold.SchemaModel

	err := a.db.NewSelect().
		Model(&rows).
		Where("json_schema::text LIKE ?", "%x-unique%").
		Order("key ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("query schemas: %w", err)
	}

	keys := make([]string, len(rows))
	for i, r := range rows {
		keys[i] = r.Key
	}
	return keys, nil
}
