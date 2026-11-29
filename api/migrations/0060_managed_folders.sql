SET LOCAL lock_timeout = '5s';

-- Managed folders: a folder whose structure belongs to one service account
-- (internal/core/managed_tree.go). Below it, only that service may add,
-- rename, move or remove items; anyone else is refused (423 managed) unless
-- someone who can manage the folder forces it, which is recorded. Contents
-- (new versions, tags, covers, locations) follow the usual rules.
--
-- Additive: three nullable columns and a partial index. ALTER TABLE takes
-- ACCESS EXCLUSIVE on nodes until this file commits, so give up after 5 s
-- rather than queue behind a long transaction; db.Migrate retries. The check
-- is NOT VALID: no existing row is managed, and skipping the scan keeps the
-- exclusive lock short. It holds for every row written from now on.
ALTER TABLE nodes
    ADD COLUMN managed_tree_by uuid REFERENCES users (id),
    ADD COLUMN managed_tree_at timestamptz,
    ADD COLUMN managed_tree_message text,
    ADD CONSTRAINT managed_tree CHECK (
        (managed_tree_by IS NULL) = (managed_tree_at IS NULL)
        AND (managed_tree_by IS NULL OR (kind = 'folder' AND parent_id IS NOT NULL))
        AND (managed_tree_message IS NULL OR (managed_tree_by IS NOT NULL AND char_length(managed_tree_message) <= 300))
    ) NOT VALID;

CREATE INDEX nodes_managed_tree ON nodes (id) WHERE managed_tree_by IS NOT NULL;
