-- Changes feed (core/changes.go): who held a grant inside a subtree when it
-- was deleted for good. The grants themselves go with the nodes (ON DELETE
-- CASCADE), so without this a client that missed the trash event cannot be
-- told that a folder shared with it directly is gone: its parent may be one
-- it cannot read, and the feed never names a node to someone who could not
-- read it. Only ever read to answer "did this caller hold a grant on this
-- node": never listed, never in an event's data.
SET LOCAL lock_timeout = '5s';

CREATE TABLE purged_grants (
    root_id        uuid NOT NULL,          -- the node.purged event's node
    node_id        uuid NOT NULL,          -- the node the grant was on (root or below)
    principal_type text NOT NULL,
    principal_id   uuid,
    purged_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX purged_grants_root ON purged_grants (root_id);
