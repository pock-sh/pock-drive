-- A restored version reuses the old version's stored object, so object keys
-- are shared within a node's history (purge removes them together).
ALTER TABLE versions DROP CONSTRAINT versions_object_key_key;
CREATE INDEX versions_object_key ON versions (object_key);

-- Windowed activity queries (admin overview).
CREATE INDEX events_at ON events (at);
