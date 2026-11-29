-- pock-drive core schema: people, the node tree, versions, access, links,
-- the event log (audit + outbox), the job queue and the search index.

CREATE EXTENSION IF NOT EXISTS vector;

-- People are Pock identities; the drive never creates its own accounts.
-- subject is the stable Pock subject from the service-access decision.
CREATE TABLE users (
    id            uuid PRIMARY KEY,
    subject       text NOT NULL UNIQUE,
    workos_id     text UNIQUE,
    email         text NOT NULL,
    name          text NOT NULL DEFAULT '',
    is_staff      boolean NOT NULL DEFAULT false,
    base_role     text NOT NULL CHECK (base_role IN ('admin', 'member', 'guest')),
    capabilities  jsonb NOT NULL DEFAULT '{}'::jsonb,
    disabled_at   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz
);
CREATE UNIQUE INDEX users_email_lower ON users (lower(email));

CREATE TABLE groups (
    id          uuid PRIMARY KEY,
    name        text NOT NULL,
    created_by  uuid REFERENCES users(id),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX groups_name_lower ON groups (lower(name));

CREATE TABLE group_members (
    group_id  uuid NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
);
CREATE INDEX group_members_user ON group_members (user_id);

CREATE TABLE sessions (
    id_hash     bytea PRIMARY KEY,
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    user_agent  text NOT NULL DEFAULT '',
    ip          text NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions (user_id);

-- Personal tokens for the API, MCP and mount clients. Scopes narrow the
-- owner's own access; they can never widen it.
CREATE TABLE api_tokens (
    id            uuid PRIMARY KEY,
    user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name          text NOT NULL,
    token_hash    bytea NOT NULL UNIQUE,
    prefix        text NOT NULL,
    read_only     boolean NOT NULL DEFAULT false,
    root_node_id  uuid,
    expires_at    timestamptz,
    last_used_at  timestamptz,
    revoked_at    timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX api_tokens_user ON api_tokens (user_id);

-- The namespace. The root folder has a NULL parent; every other node has one.
CREATE TABLE nodes (
    id                  uuid PRIMARY KEY,
    parent_id           uuid REFERENCES nodes(id),
    kind                text NOT NULL CHECK (kind IN ('folder', 'file')),
    name                text NOT NULL,
    restricted          boolean NOT NULL DEFAULT false,
    current_version_id  uuid,
    size                bigint NOT NULL DEFAULT 0,
    mime                text NOT NULL DEFAULT '',
    created_by          uuid REFERENCES users(id),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    trashed_at          timestamptz,
    trashed_by          uuid REFERENCES users(id),
    CHECK ((parent_id IS NULL) = (name = ''))
);
CREATE UNIQUE INDEX nodes_one_root ON nodes ((parent_id IS NULL)) WHERE parent_id IS NULL;
CREATE UNIQUE INDEX nodes_sibling_name ON nodes (parent_id, lower(name)) WHERE trashed_at IS NULL;
CREATE INDEX nodes_parent ON nodes (parent_id) WHERE trashed_at IS NULL;
CREATE INDEX nodes_trashed ON nodes (trashed_at) WHERE trashed_at IS NOT NULL;

-- Closure table: one row per (ancestor, descendant) pair, including depth 0
-- for the node itself. Maintained by the application on create and move.
CREATE TABLE node_paths (
    ancestor_id    uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    descendant_id  uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    depth          int  NOT NULL,
    PRIMARY KEY (ancestor_id, descendant_id)
);
CREATE INDEX node_paths_descendant ON node_paths (descendant_id, depth);

-- Every file version is its own immutable S3 object; nothing is overwritten.
CREATE TABLE versions (
    id          uuid PRIMARY KEY,
    node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    number      int  NOT NULL,
    object_key  text NOT NULL UNIQUE,
    size        bigint NOT NULL,
    mime        text NOT NULL DEFAULT '',
    sha256      text,
    status      text NOT NULL CHECK (status IN ('pending', 'ready', 'failed')),
    upload_id   text,
    created_by  uuid REFERENCES users(id),
    created_at  timestamptz NOT NULL DEFAULT now(),
    ready_at    timestamptz,
    UNIQUE (node_id, number)
);
ALTER TABLE nodes ADD CONSTRAINT nodes_current_version
    FOREIGN KEY (current_version_id) REFERENCES versions(id) DEFERRABLE INITIALLY DEFERRED;

-- Derived artifacts (thumbnails, previews, extracted text) per version.
CREATE TABLE derivatives (
    version_id  uuid NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
    kind        text NOT NULL,
    object_key  text NOT NULL,
    mime        text NOT NULL,
    size        bigint NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (version_id, kind)
);

-- Item access. principal_type 'all_staff' has a NULL principal_id.
CREATE TABLE grants (
    id              uuid PRIMARY KEY,
    node_id         uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    principal_type  text NOT NULL CHECK (principal_type IN ('user', 'group', 'all_staff')),
    principal_id    uuid,
    role            text NOT NULL CHECK (role IN ('viewer', 'contributor', 'editor', 'manager')),
    created_by      uuid REFERENCES users(id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((principal_type = 'all_staff') = (principal_id IS NULL))
);
CREATE UNIQUE INDEX grants_unique ON grants (node_id, principal_type, coalesce(principal_id, '00000000-0000-0000-0000-000000000000'::uuid));
CREATE INDEX grants_principal ON grants (principal_type, principal_id);

-- Share links are their own principal. Only the token hash is stored.
CREATE TABLE share_links (
    id              uuid PRIMARY KEY,
    node_id         uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    token_hash      bytea NOT NULL UNIQUE,
    mode            text NOT NULL CHECK (mode IN ('view', 'download', 'upload')),
    password_hash   text,
    expires_at      timestamptz,
    max_uses        int,
    uses            int NOT NULL DEFAULT 0,
    created_by      uuid NOT NULL REFERENCES users(id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    revoked_at      timestamptz,
    revoked_by      uuid REFERENCES users(id)
);
CREATE INDEX share_links_node ON share_links (node_id);

-- The event log. Every mutation writes its row in the same transaction as
-- the change, so it is at once the audit log, the webhook outbox, the
-- pipeline trigger and the live feed. Routine events (reads, listings) go
-- through the same table but are flagged so default views skip them.
CREATE TABLE events (
    seq         bigserial PRIMARY KEY,
    id          uuid NOT NULL UNIQUE,
    type        text NOT NULL,
    routine     boolean NOT NULL DEFAULT false,
    actor_id    uuid REFERENCES users(id),
    actor_kind  text NOT NULL CHECK (actor_kind IN ('user', 'link', 'system', 'admin_override')),
    link_id     uuid,
    channel     text NOT NULL,
    node_id     uuid,
    data        jsonb NOT NULL DEFAULT '{}'::jsonb,
    client      jsonb NOT NULL DEFAULT '{}'::jsonb,
    at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX events_node ON events (node_id, seq DESC);
CREATE INDEX events_actor ON events (actor_id, seq DESC);
CREATE INDEX events_significant ON events (seq DESC) WHERE NOT routine;

-- Job queue claimed with FOR UPDATE SKIP LOCKED. kind decides which
-- process (Go api or Python worker) claims it.
CREATE TABLE jobs (
    id          bigserial PRIMARY KEY,
    kind        text NOT NULL,
    payload     jsonb NOT NULL,
    status      text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'done', 'failed')),
    attempts    int  NOT NULL DEFAULT 0,
    max_attempts int NOT NULL DEFAULT 8,
    run_after   timestamptz NOT NULL DEFAULT now(),
    locked_by   text,
    locked_at   timestamptz,
    last_error  text,
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX jobs_ready ON jobs (kind, run_after) WHERE status = 'queued';

-- Folder subscriptions: signed webhooks for CRUD inside a folder.
CREATE TABLE webhooks (
    id                   uuid PRIMARY KEY,
    node_id              uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    url                  text NOT NULL,
    secret               text NOT NULL,
    event_types          text[] NOT NULL,
    include_descendants  boolean NOT NULL DEFAULT true,
    created_by           uuid NOT NULL REFERENCES users(id),
    created_at           timestamptz NOT NULL DEFAULT now(),
    disabled_at          timestamptz
);
CREATE INDEX webhooks_node ON webhooks (node_id) WHERE disabled_at IS NULL;

CREATE TABLE webhook_deliveries (
    id            uuid PRIMARY KEY,
    webhook_id    uuid NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    event_id      uuid NOT NULL,
    status        text NOT NULL CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts      int  NOT NULL DEFAULT 0,
    response_code int,
    last_error    text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    delivered_at  timestamptz,
    UNIQUE (webhook_id, event_id)
);

-- Search index: one row per searchable piece (page, passage, image, frame).
-- locator says where in the file the piece lives (page, seconds, ...).
CREATE TABLE chunks (
    id             bigserial PRIMARY KEY,
    node_id        uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    version_id     uuid NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
    ordinal        int  NOT NULL,
    modality       text NOT NULL CHECK (modality IN ('text', 'image', 'audio', 'video')),
    locator        jsonb NOT NULL DEFAULT '{}'::jsonb,
    content        text NOT NULL DEFAULT '',
    tsv            tsvector GENERATED ALWAYS AS (to_tsvector('simple', content)) STORED,
    embedding      vector(768),
    model_version  text,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (version_id, ordinal)
);
CREATE INDEX chunks_node ON chunks (node_id);
CREATE INDEX chunks_tsv ON chunks USING gin (tsv);
CREATE INDEX chunks_embedding ON chunks USING hnsw (embedding vector_cosine_ops);
