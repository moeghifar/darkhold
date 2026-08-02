package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/moeghifar/darkhold/module/content/entity"
)

type repository struct {
	db bun.IDB
}

// New builds the repository on a database handle the caller owns.
//
// It takes bun.IDB rather than *bun.DB so a caller can pass a transaction and
// have this layer participate in it — which is what lets an embedded host wrap
// Darkhold writes in its own unit of work.
func New(db bun.IDB) Repository {
	return &repository{db: db}
}

func (r *repository) GetByKey(ctx context.Context, key string) (entity.Schema, error) {
	var m Model

	err := r.db.NewSelect().Model(&m).Where("key = ?", key).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return entity.Schema{}, fmt.Errorf("schema %q: %w", key, entity.ErrNotFound)
	case err != nil:
		return entity.Schema{}, fmt.Errorf("select schema %q: %w", key, err)
	}

	return m.toEntity(), nil
}

func (r *repository) Create(ctx context.Context, in entity.Schema) (entity.Schema, error) {
	m := Model{
		Key:        in.Key,
		Name:       in.Name,
		JSONSchema: in.JSONSchema,
		Version:    1,
	}

	if _, err := r.db.NewInsert().Model(&m).Returning("*").Exec(ctx); err != nil {
		return entity.Schema{}, fmt.Errorf("insert schema %q: %w", in.Key, err)
	}
	return m.toEntity(), nil
}

func (r *repository) UpdateBody(ctx context.Context, key string, body []byte) (entity.Schema, error) {
	var m Model

	// version = version + 1 is computed by the database, not read-then-written,
	// so two concurrent registrations cannot both bump it to the same number.
	err := r.db.NewUpdate().
		Model(&m).
		Set("json_schema = ?", string(body)).
		Set("version = version + 1").
		Set("updated_at = now()").
		Where("key = ?", key).
		Returning("*").
		Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return entity.Schema{}, fmt.Errorf("schema %q: %w", key, entity.ErrNotFound)
	case err != nil:
		return entity.Schema{}, fmt.Errorf("update schema %q: %w", key, err)
	}

	return m.toEntity(), nil
}

func (r *repository) List(ctx context.Context) ([]entity.Schema, error) {
	var ms []Model

	if err := r.db.NewSelect().Model(&ms).Order("key ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}

	out := make([]entity.Schema, len(ms))
	for i := range ms {
		out[i] = ms[i].toEntity()
	}
	return out, nil
}

// toEntity maps the row model into the domain type. The mapping only ever runs
// in this direction — entity imports nothing from here.
func (m Model) toEntity() entity.Schema {
	return entity.Schema{
		ID:         m.ID,
		Key:        m.Key,
		Name:       m.Name,
		JSONSchema: m.JSONSchema,
		Version:    m.Version,
		CreatedAt:  m.CreatedAt,
		UpdatedAt:  m.UpdatedAt,
	}
}
