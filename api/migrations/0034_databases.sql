-- Databases (docs/databases.md): SQLite files the drive reads and writes.
-- Additive only: new tables, nothing existing is rewritten. The
-- feature stays off (and these stay empty) unless DRIVE_DATABASES=1.
SET LOCAL lock_timeout = '5s';

-- One row per database file the drive has written to or configured.
-- seq is the last commit's number (database_commits.seq). A protected
-- database (registered statements, or switched on by a manager) has its
-- bytes replaced outside a transaction only by the manage right, and its
-- rows edited directly only if editors_edit_rows.
CREATE TABLE databases (
    node_id            uuid PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    seq                bigint NOT NULL DEFAULT 0,
    protected          boolean NOT NULL DEFAULT false,
    editors_edit_rows  boolean NOT NULL DEFAULT false,
    -- Bumped whenever the statements or operations change: a transaction
    -- validated against one registry publishes only if it is still current.
    registry_seq       bigint NOT NULL DEFAULT 0,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);

-- The named statements writers may run, registered by whoever holds the
-- database-manage right. An internal statement runs only as a step of a
-- registered operation, never called on its own.
CREATE TABLE database_statements (
    node_id      uuid NOT NULL REFERENCES databases(node_id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    sql          text NOT NULL,
    description  text NOT NULL DEFAULT '',
    params       text[] NOT NULL DEFAULT '{}',
    internal     boolean NOT NULL DEFAULT false,
    updated_by   uuid REFERENCES users(id),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, name)
);

-- Registered operations: a named, ordered group of statements with declared
-- params, run only as a whole. steps is [{"statement": name, "each": param
-- or null}] (each: the step runs once per object of that array param).
-- Callable by min_role (editor: the write right; manager: the manage
-- right) and, when principals is not empty, only by those people, service
-- accounts or groups ([{"type": "user" | "group", "id": uuid}]).
CREATE TABLE database_registered_operations (
    node_id      uuid NOT NULL REFERENCES databases(node_id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    description  text NOT NULL DEFAULT '',
    params       text[] NOT NULL DEFAULT '{}',
    steps        jsonb NOT NULL,
    min_role     text NOT NULL DEFAULT 'editor' CHECK (min_role IN ('editor', 'manager')),
    principals   jsonb NOT NULL DEFAULT '[]',
    updated_by   uuid REFERENCES users(id),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, name)
);

-- Every head move: the change log consumers page through. kind commit: a
-- published transaction, edit or migration, and its idempotency record
-- (written in the transaction that moves the head); kind replaced: the
-- head moved outside the transaction path (an upload, a WebDAV save, a
-- restore), recorded in the same transaction as that move, so a cursor
-- never misses a head change. operations: the registered operations the
-- commit ran, in order.
-- result is what a replay of the operation_id answers: at most 64 KiB
-- (result_truncated: returned rows were dropped to fit), and NULL once
-- older than DRIVE_DATABASES_RESULT_DAYS (the row itself stays).
CREATE TABLE database_commits (
    node_id          uuid NOT NULL REFERENCES databases(node_id) ON DELETE CASCADE,
    seq              bigint NOT NULL,
    kind             text NOT NULL DEFAULT 'commit' CHECK (kind IN ('commit', 'replaced')),
    operation_id     text CHECK (length(operation_id) BETWEEN 1 AND 200),
    request_hash     text NOT NULL,
    version_id       uuid NOT NULL,
    base_version_id  uuid,
    statements       text[] NOT NULL,
    operations       text[] NOT NULL DEFAULT '{}',
    how              text,
    actor_id         uuid REFERENCES users(id),
    result           jsonb,
    result_truncated boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, seq),
    UNIQUE (node_id, operation_id),
    CHECK (kind = 'replaced' OR operation_id IS NOT NULL)
);
CREATE INDEX database_commits_result_at ON database_commits (created_at) WHERE result IS NOT NULL;

-- Databases created through the API with an operation_id: a retry by the
-- same creator answers with the database it made.
CREATE TABLE database_creates (
    scope         text NOT NULL,
    operation_id  text NOT NULL CHECK (length(operation_id) BETWEEN 1 AND 200),
    request_hash  text NOT NULL,
    -- Deferred: a create claims its operation id first, before its node
    -- exists, so a concurrent retry waits on the claim instead of racing
    -- the node's name.
    node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, operation_id)
);

-- The admin monitor's operations log: every write attempt (committed,
-- conflict, refused, error) and slow or failed reads. Statement names and
-- counts only: never parameter values, and SQL text only for a slow or
-- failed read (cut to 500 characters). Pruned after
-- DRIVE_DATABASES_OPLOG_DAYS (30).
CREATE TABLE database_operations (
    id            uuid PRIMARY KEY,
    node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('query', 'transaction', 'edit', 'migrate', 'create', 'statements', 'settings')),
    actor_id      uuid REFERENCES users(id) ON DELETE SET NULL,
    token_name    text,
    channel       text NOT NULL,
    statements    text[] NOT NULL DEFAULT '{}',
    operation_id  text,
    outcome       text NOT NULL CHECK (outcome IN ('committed', 'replayed', 'conflict', 'refused', 'error', 'ok')),
    reason        text,
    rows_changed  bigint NOT NULL DEFAULT 0,
    version_id    uuid,
    attempts      int NOT NULL DEFAULT 0,
    queue_ms      int NOT NULL DEFAULT 0,
    duration_ms   int NOT NULL DEFAULT 0,
    sql_excerpt   text,
    at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX database_operations_at ON database_operations (at DESC);
CREATE INDEX database_operations_node_at ON database_operations (node_id, at DESC);

-- Reads per database per hour (each SELECT is counted, not stored).
CREATE TABLE database_read_stats (
    node_id      uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    hour         timestamptz NOT NULL,
    reads        bigint NOT NULL DEFAULT 0,
    errors       bigint NOT NULL DEFAULT 0,
    duration_ms  bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, hour)
);

-- Work running or queued for a private copy, on any replica. A row lives
-- while its replica keeps heartbeating it; one whose heartbeat is older
-- than 30 seconds is stale (that replica stopped) and is ignored and
-- removed.
CREATE TABLE database_inflight (
    id            uuid PRIMARY KEY,
    node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    kind          text NOT NULL,
    state         text NOT NULL CHECK (state IN ('queued', 'running')),
    actor_id      uuid REFERENCES users(id) ON DELETE SET NULL,
    channel       text NOT NULL,
    statements    text[] NOT NULL DEFAULT '{}',
    replica       text NOT NULL,
    started_at    timestamptz NOT NULL DEFAULT now(),
    heartbeat_at  timestamptz NOT NULL DEFAULT now()
);
