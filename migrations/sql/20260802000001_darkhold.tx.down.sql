-- Reverse of 00001_darkhold.tx.up.sql. Dropped in dependency order: object_index
-- references objects, objects references schemas.

DROP TABLE IF EXISTS darkhold_object_index;

--bun:split

DROP TABLE IF EXISTS darkhold_objects;

--bun:split

DROP TABLE IF EXISTS darkhold_schemas;
