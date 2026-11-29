-- Fast name matching (ILIKE '%term%') for search and the live search box.
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE INDEX nodes_name_trgm ON nodes USING gin (name gin_trgm_ops) WHERE trashed_at IS NULL;

-- Recent files, newest first.
CREATE INDEX nodes_recent ON nodes (updated_at DESC)
    WHERE kind = 'file' AND trashed_at IS NULL AND current_version_id IS NOT NULL;

-- drive_readable filters a candidate set down to what the caller can read,
-- with the same answer as drive_access_rank(...) >= 1 per node but far less
-- work: an unrestricted node's rank is its parent's rank or a grant on the
-- node itself (restriction is what cuts inheritance), so the full ancestor
-- walk runs once per distinct parent, and per node only when the node is
-- restricted, the root, or holds a grant of its own.
CREATE FUNCTION drive_readable(p_user uuid, p_staff boolean, p_admin boolean, p_ids uuid[]) RETURNS SETOF uuid
STABLE LANGUAGE sql AS $$
    WITH c AS MATERIALIZED (
        SELECT n.id, n.parent_id, n.restricted FROM nodes n WHERE n.id = ANY(p_ids)
    ), par AS MATERIALIZED (
        SELECT p.id, drive_access_rank(p_user, p_staff, p_admin, p.id) AS r
        FROM (SELECT DISTINCT parent_id AS id FROM c WHERE parent_id IS NOT NULL AND NOT restricted) p
    )
    SELECT c.id FROM c LEFT JOIN par ON par.id = c.parent_id
    WHERE CASE
        WHEN NOT c.restricted AND par.r >= 1 THEN true
        WHEN NOT c.restricted AND c.parent_id IS NOT NULL
             AND NOT EXISTS (SELECT 1 FROM grants g WHERE g.node_id = c.id) THEN false
        ELSE drive_access_rank(p_user, p_staff, p_admin, c.id) >= 1
    END
$$;
