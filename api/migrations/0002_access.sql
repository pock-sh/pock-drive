-- Access evaluation in SQL, so listings and search can filter by permission
-- inside the query instead of after it.

ALTER TABLE nodes ADD COLUMN trashed_root boolean NOT NULL DEFAULT false;
ALTER TABLE share_links ADD COLUMN token_enc bytea;

CREATE FUNCTION drive_role_rank(r text) RETURNS int
IMMUTABLE LANGUAGE sql AS $$
    SELECT CASE r WHEN 'viewer' THEN 1 WHEN 'contributor' THEN 2
                  WHEN 'editor' THEN 3 WHEN 'manager' THEN 4 ELSE 0 END
$$;

-- Highest grant a person holds on a node through itself or its ancestors.
-- A restricted node stops inheritance: grants above the nearest restricted
-- ancestor (or the node itself) don't count. Grants on the restricted node do.
CREATE FUNCTION drive_grant_rank(p_user uuid, p_staff boolean, p_node uuid) RETURNS int
STABLE LANGUAGE sql AS $$
    WITH anc AS (
        SELECT np.ancestor_id, np.depth, n.restricted
        FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
        WHERE np.descendant_id = p_node
    ), cutoff AS (
        SELECT coalesce(min(depth) FILTER (WHERE restricted), 2147483647) AS d FROM anc
    )
    SELECT coalesce(max(drive_role_rank(g.role)), 0)
    FROM anc JOIN cutoff ON anc.depth <= cutoff.d
    JOIN grants g ON g.node_id = anc.ancestor_id
    WHERE (g.principal_type = 'user' AND g.principal_id = p_user)
       OR (g.principal_type = 'all_staff' AND p_staff)
       OR (g.principal_type = 'group' AND g.principal_id IN
            (SELECT group_id FROM group_members WHERE user_id = p_user))
$$;

-- True when the node or any ancestor is restricted.
CREATE FUNCTION drive_in_restricted(p_node uuid) RETURNS boolean
STABLE LANGUAGE sql AS $$
    SELECT EXISTS (
        SELECT 1 FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
        WHERE np.descendant_id = p_node AND n.restricted
    )
$$;

-- Rank used for read filtering. Admins are implicit managers everywhere
-- except inside restricted areas, where only their grants count (opening a
-- restricted item without a grant is an audited override, decided in Go).
CREATE FUNCTION drive_access_rank(p_user uuid, p_staff boolean, p_admin boolean, p_node uuid) RETURNS int
STABLE LANGUAGE sql AS $$
    SELECT CASE
        WHEN p_admin AND NOT drive_in_restricted(p_node) THEN 4
        ELSE drive_grant_rank(p_user, p_staff, p_node)
    END
$$;

-- Event consumers (webhook dispatcher) keep their position here so nothing
-- is missed across restarts.
CREATE TABLE outbox_cursors (
    name  text PRIMARY KEY,
    seq   bigint NOT NULL DEFAULT 0
);

-- Dev-mode stand-in for central access grants created by invites.
CREATE TABLE dev_access (
    email       text PRIMARY KEY,
    name        text NOT NULL,
    is_staff    boolean NOT NULL,
    expires_at  timestamptz,
    reason      text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- Lets the API show "indexing…" per version cheaply.
CREATE INDEX jobs_version_open ON jobs ((payload->>'version_id')) WHERE status IN ('queued', 'running');

-- Uploads that arrive through a share link record the link, not a user.
ALTER TABLE versions ADD COLUMN link_id uuid REFERENCES share_links(id) ON DELETE SET NULL;
