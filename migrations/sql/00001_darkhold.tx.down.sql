-- Reverse of 00001_darkhold.tx.up.sql. Dropped in dependency order: object_index
-- references objects, objects references schemas.

DROP TABLE IF EXISTS object_index;

--bun:split

DROP TABLE IF EXISTS objects;

--bun:split

DROP TABLE IF EXISTS schemas;
