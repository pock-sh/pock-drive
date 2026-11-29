-- Governance: legal holds, retention and quotas on folders, site settings
-- (trash auto-purge, the mass-delete guard), incidents with paused writes,
-- and expiring, reviewable grants.

-- A legal hold pins a folder's subtree: nothing at or under it can be
-- trashed, deleted forever, moved out, or lose a stored version while the
-- hold is active. Released holds stay as the record of what was held.
CREATE TABLE legal_holds (
    id              uuid PRIMARY KEY,
    node_id         uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    reason          text NOT NULL CHECK (length(reason) BETWEEN 1 AND 2000),
    created_by      uuid REFERENCES users(id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    released_at     timestamptz,
    released_by     uuid REFERENCES users(id),
    release_reason  text
);
CREATE INDEX legal_holds_active ON legal_holds (node_id) WHERE released_at IS NULL;

-- True when the node or any ancestor has an active hold.
CREATE FUNCTION drive_held(p_node uuid) RETURNS boolean
STABLE LANGUAGE sql AS $$
    SELECT EXISTS (
        SELECT 1 FROM node_paths np JOIN legal_holds h ON h.node_id = np.ancestor_id
        WHERE np.descendant_id = p_node AND h.released_at IS NULL
    )
$$;

-- Versions are only ever deleted with their node today (purge), which the
-- API refuses under a hold. This catches any other path, now or later
-- (version pruning, a stray script): a held version can't be deleted.
CREATE FUNCTION drive_hold_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status = 'ready' AND drive_held(OLD.node_id) THEN
        RAISE EXCEPTION 'version % is under legal hold', OLD.id;
    END IF;
    RETURN OLD;
END
$$;
CREATE TRIGGER versions_hold_guard BEFORE DELETE ON versions
    FOR EACH ROW EXECUTE FUNCTION drive_hold_guard();

-- Per-folder policy. Retention: nothing at or under the folder is deleted
-- forever until its newest content is this many days old. Quota: uploads
-- and moves that would take the folder's stored bytes (every version,
-- trash included, plus uploads in flight) over it are refused.
CREATE TABLE folder_policies (
    node_id         uuid PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    retention_days  int CHECK (retention_days BETWEEN 1 AND 36500),
    quota_bytes     bigint CHECK (quota_bytes > 0),
    updated_by      uuid REFERENCES users(id),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- Site-wide settings an admin changes at runtime (one JSON value per key).
CREATE TABLE settings (
    key         text PRIMARY KEY,
    value       jsonb NOT NULL,
    updated_by  uuid REFERENCES users(id),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- A person whose writes are paused can still read; every change is refused
-- until an admin resumes them (after a mass-delete incident, say).
ALTER TABLE users ADD COLUMN writes_paused_at timestamptz;
ALTER TABLE users ADD COLUMN writes_paused_reason text;

-- Bursts of deletes, overwrites or encrypted-looking rewrites by one
-- person. At most one open incident per person; it grows while the burst
-- goes on.
CREATE TABLE incidents (
    id            uuid PRIMARY KEY,
    actor_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    rules         text[] NOT NULL,
    status        text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved')),
    window_start  timestamptz NOT NULL,
    window_end    timestamptz NOT NULL,
    counts        jsonb NOT NULL DEFAULT '{}'::jsonb,
    samples       jsonb NOT NULL DEFAULT '[]'::jsonb,
    paused        boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    resolved_at   timestamptz,
    resolved_by   uuid REFERENCES users(id),
    resolution    text
);
CREATE UNIQUE INDEX incidents_open_actor ON incidents (actor_id) WHERE status = 'open';
CREATE INDEX incidents_recent ON incidents (created_at DESC);

-- Bulk restore finds what one person changed in a window.
CREATE INDEX versions_created_by ON versions (created_by, created_at) WHERE status = 'ready';
CREATE INDEX nodes_trashed_by ON nodes (trashed_by, trashed_at) WHERE trashed_root AND trashed_at IS NOT NULL;

-- Grants can expire, and access reviews record who last confirmed a grant
-- or link. An expired grant stops counting at once; a chore then deletes
-- it with an access.expired event.
ALTER TABLE grants ADD COLUMN expires_at timestamptz;
ALTER TABLE grants ADD COLUMN reviewed_at timestamptz;
ALTER TABLE grants ADD COLUMN reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX grants_expiring ON grants (expires_at) WHERE expires_at IS NOT NULL;
ALTER TABLE share_links ADD COLUMN reviewed_at timestamptz;
ALTER TABLE share_links ADD COLUMN reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX share_links_creator ON share_links (created_by);

-- Same as 0002 apart from the expiry: expired grants don't count.
CREATE OR REPLACE FUNCTION drive_grant_rank(p_user uuid, p_staff boolean, p_node uuid) RETURNS int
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
    WHERE (g.expires_at IS NULL OR g.expires_at > now())
      AND ((g.principal_type = 'user' AND g.principal_id = p_user)
       OR (g.principal_type = 'all_staff' AND p_staff)
       OR (g.principal_type = 'group' AND g.principal_id IN
            (SELECT group_id FROM group_members WHERE user_id = p_user)))
$$;
