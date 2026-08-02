-- The host application's own table.
--
-- Numbered 00002 so it runs after Darkhold's 00001. Both live in one migrator
-- run: there is no second migration tool, no second bookkeeping table, and no
-- ordering ambiguity between the host's schema and Darkhold's.

CREATE TABLE host_invoices (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- References a Darkhold object id. Left as a plain UUID rather than a real
    -- foreign key: content objects are soft-deleted, and a hard FK would block
    -- that. The host owns this trade-off, not Darkhold.
    object_id   UUID,
    reference   TEXT NOT NULL UNIQUE,
    amount      NUMERIC NOT NULL CHECK (amount >= 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
