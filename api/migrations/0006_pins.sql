-- Pinned folders: each person's own shortcuts in the sidebar.
CREATE TABLE pins (
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    node_id    uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    position   int  NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, node_id)
);

-- Live activity lists running and recently failed jobs per version.
CREATE INDEX jobs_active ON jobs (id DESC) WHERE status IN ('queued', 'running', 'failed');
