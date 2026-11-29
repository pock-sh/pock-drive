-- Shortcuts: a node that points at another node, like a symlink. It grants
-- nothing: following one needs your own access to the target. target_id goes
-- NULL when the target is deleted forever, leaving a broken shortcut.
-- (Shortcuts to Nucleus paths will add a target_uri alongside.)
ALTER TABLE nodes DROP CONSTRAINT nodes_kind_check;
ALTER TABLE nodes ADD CONSTRAINT nodes_kind_check CHECK (kind IN ('folder', 'file', 'shortcut'));
ALTER TABLE nodes ADD COLUMN target_id uuid REFERENCES nodes(id) ON DELETE SET NULL;
ALTER TABLE nodes ADD CONSTRAINT nodes_target_kind CHECK (target_id IS NULL OR kind = 'shortcut');
CREATE INDEX nodes_target ON nodes (target_id) WHERE target_id IS NOT NULL;

-- A folder's custom cover image, stored at covers/<folder id>/<cover_id>.
-- A new cover gets a new id, so its URL changes and caches stay correct.
ALTER TABLE nodes ADD COLUMN cover_id uuid;
ALTER TABLE nodes ADD COLUMN cover_mime text;
ALTER TABLE nodes ADD CONSTRAINT nodes_cover_kind CHECK (cover_id IS NULL OR (kind = 'folder' AND cover_mime IS NOT NULL));
