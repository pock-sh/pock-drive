-- WebDAV locks (docs/api.md "WebDAV"). Finder mounts read-only unless LOCK
-- works, and production runs two API replicas, so a lock lives here rather
-- than in one process: a LOCK through one replica holds on the other, and
-- its refresh or UNLOCK can land on either.
CREATE TABLE dav_locks (
    token      uuid PRIMARY KEY,
    node_id    uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    exclusive  boolean NOT NULL DEFAULT true,
    deep       boolean NOT NULL DEFAULT false, -- Depth: infinity on a folder
    owner      text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX dav_locks_node ON dav_locks (node_id);
