-- Copying inside the drive (POST /nodes/{id}/copy, docs/api.md "Copy").

-- Objects a copy is writing: each destination key is recorded here before
-- storage copies it, and the row goes in the transaction that makes the
-- version pointing at it. A row left behind (the process stopped, the
-- request was cut off) names an object no version uses; the copy reaper
-- deletes it after copyOrphanAge, never while a version holds the key.
CREATE TABLE copy_objects (
    object_key text PRIMARY KEY CHECK (object_key LIKE 'objects/%'),
    run_id     uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copy_objects_run ON copy_objects (run_id);
CREATE INDEX copy_objects_age ON copy_objects (created_at);

-- Idempotency keys: a repeat of a request (same person, same key) gets the
-- first answer instead of a second copy. result is NULL while the first is
-- still running; the running copy moves heartbeat_at every few seconds, and
-- one whose heartbeat stopped (the process died) is taken over by a retry.
-- Kept for a day.
CREATE TABLE copy_requests (
    actor_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key          text NOT NULL CHECK (length(key) BETWEEN 1 AND 200),
    request      text NOT NULL,
    run_id       uuid NOT NULL,
    result       jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    heartbeat_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (actor_id, key)
);
CREATE INDEX copy_requests_age ON copy_requests (created_at);

-- drive_grant_rank counting only grants with no expiry: what a person keeps
-- once their temporary grants run out. A copy needs this rank, so access
-- lent for a while never becomes a permanent copy.
CREATE FUNCTION drive_lasting_rank(p_user uuid, p_staff boolean, p_node uuid) RETURNS int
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
    WHERE g.expires_at IS NULL
      AND ((g.principal_type = 'user' AND g.principal_id = p_user)
       OR (g.principal_type = 'all_staff' AND p_staff)
       OR (g.principal_type = 'group' AND g.principal_id IN
            (SELECT group_id FROM group_members WHERE user_id = p_user)))
$$;
