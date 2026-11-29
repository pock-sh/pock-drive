-- Client-supplied modified time (core/modtime.go): the file's own date on
-- the machine it came from, distinct from the server's updated_at. Files keep
-- it per version, folders on the node. Never used for ordering, retention,
-- holds or access. Nullable, no default: adding them rewrites nothing.
SET LOCAL lock_timeout = '5s';

ALTER TABLE nodes ADD COLUMN modified_at timestamptz;
ALTER TABLE versions ADD COLUMN modified_at timestamptz;
