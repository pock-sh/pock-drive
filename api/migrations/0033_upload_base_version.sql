-- A conditional save (POST /api/v1/uploads with conflict new_version and
-- base_version_id): the version the client read, checked again when the
-- upload completes, so a save that finished in between isn't overwritten.
-- Nullable without a default: a catalogue-only change, nothing rewritten.
SET LOCAL lock_timeout = '5s';

ALTER TABLE versions ADD COLUMN base_version_id uuid;
