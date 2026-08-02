-- Darkhold — the complete schema. One file, so a host application can copy it
-- into its own migrations directory unchanged.
--
-- Spec: research/01-data-model.md. Three tables: `schemas` defines content
-- types, `objects` holds current state, `object_index` makes fields queryable.
--
-- Requires PostgreSQL 13+ for the built-in gen_random_uuid(). On 12 or older,
-- CREATE EXTENSION IF NOT EXISTS pgcrypto first. Target is 15+.
--
-- The --bun:split markers separate statements for bun's migrator. Any other
-- migration tool can ignore them: they are SQL comments.


-- ---------------------------------------------------------------------------
-- 1. schemas — the content type registry
-- ---------------------------------------------------------------------------
--
-- `key` is fully UNIQUE, not partial, unlike every other unique constraint in
-- this design: objects.schema_key REFERENCES darkhold_schemas(key), and Postgres will
-- not accept a partial unique index as a foreign-key target. The consequence is
-- intended — a soft-deleted content type's key is never reusable, so recreating
-- `users` after deleting it conflicts rather than silently adopting the
-- orphaned objects.

CREATE TABLE darkhold_schemas (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    key         TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    json_schema JSONB NOT NULL,
    version     INT  NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at  TIMESTAMPTZ
);

-- No separate index on `key`: the UNIQUE constraint above already provides one.

--bun:split


-- ---------------------------------------------------------------------------
-- 2. objects — content payload, current state only
-- ---------------------------------------------------------------------------

CREATE TABLE darkhold_objects (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    schema_key  TEXT NOT NULL REFERENCES darkhold_schemas(key),
    unique_key  TEXT NOT NULL,
    data        JSONB NOT NULL DEFAULT '{}',
    status      TEXT  NOT NULL DEFAULT 'draft',
    version     INT   NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at  TIMESTAMPTZ
);

--bun:split

-- PARTIAL, not a column-level UNIQUE. Soft-deleted rows must not hold their key
-- hostage, or a deleted user's email could never be re-registered.
CREATE UNIQUE INDEX uq_darkhold_objects_unique_key ON darkhold_objects(unique_key) WHERE deleted_at IS NULL;

--bun:split

-- The trailing `id DESC` is mandatory, not cosmetic: created_at is not unique,
-- and keyset pagination over a non-unique key silently drops or repeats rows at
-- page boundaries. Serves listing, offset pagination and cursor pagination alike.
CREATE INDEX idx_darkhold_objects_page ON darkhold_objects(schema_key, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;

--bun:split

CREATE INDEX idx_darkhold_objects_data_gin ON darkhold_objects USING GIN (data jsonb_path_ops);

--bun:split


-- ---------------------------------------------------------------------------
-- 3. object_index — typed, columnar universal index
-- ---------------------------------------------------------------------------
--
-- 1 object -> N rows, one per indexed field path. Exactly one typed column is
-- populated per row, selected by value_type.

CREATE TABLE darkhold_object_index (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    object_id   UUID NOT NULL REFERENCES darkhold_objects(id) ON DELETE CASCADE,
    schema_key  TEXT NOT NULL,
    index_key   TEXT NOT NULL,
    value_type  TEXT NOT NULL,

    type_string   TEXT,
    type_number   NUMERIC,
    type_bool     BOOLEAN,
    type_datetime TIMESTAMPTZ,
    type_uuid     UUID,
    type_fulltext TSVECTOR
);

--bun:split

CREATE INDEX ix_darkhold_idx_string ON darkhold_object_index(schema_key, index_key, type_string) WHERE type_string IS NOT NULL;

--bun:split

CREATE INDEX ix_darkhold_idx_bool ON darkhold_object_index(schema_key, index_key, type_bool) WHERE type_bool IS NOT NULL;

--bun:split

-- Trailing object_id on the two sortable types only: keyset pagination needs the
-- tiebreaker resolvable from the index. Widening string/bool/uuid would buy
-- nothing and cost writes.
CREATE INDEX ix_darkhold_idx_number ON darkhold_object_index(schema_key, index_key, type_number, object_id) WHERE type_number IS NOT NULL;

--bun:split

CREATE INDEX ix_darkhold_idx_datetime ON darkhold_object_index(schema_key, index_key, type_datetime, object_id) WHERE type_datetime IS NOT NULL;

--bun:split

-- Unscoped on purpose: omitting schema_key is what makes the whole related graph
-- fetchable in one scan (index_key='user_id' AND type_uuid=:uid returns
-- identities, credentials, sessions and histories together).
CREATE INDEX ix_darkhold_idx_uuid ON darkhold_object_index(index_key, type_uuid) WHERE type_uuid IS NOT NULL;

--bun:split

-- The scoped twin, for when one type is wanted. Keep both; let the planner choose.
CREATE INDEX ix_darkhold_idx_uuid_scoped ON darkhold_object_index(schema_key, index_key, type_uuid) WHERE type_uuid IS NOT NULL;

--bun:split

-- Partial: most rows have type_fulltext IS NULL, and without the predicate the
-- GIN index would carry every row in the table for nothing.
CREATE INDEX ix_darkhold_idx_fulltext ON darkhold_object_index USING GIN (type_fulltext) WHERE type_fulltext IS NOT NULL;

--bun:split

-- Serves DELETE FROM object_index WHERE object_id = :id, run on every write.
CREATE INDEX ix_darkhold_idx_object ON darkhold_object_index(object_id);
