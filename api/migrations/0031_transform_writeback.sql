-- Write-backs into generated folders (docs/transforms.md, "Write-backs").
-- ALTER TABLE takes ACCESS EXCLUSIVE on transform_bindings until this file
-- commits: give up after 5 s rather than queue behind a long transaction
-- (and stall every listing behind the ALTER); db.Migrate retries. The new
-- column is nullable with no default, so adding it rewrites nothing; NULL
-- reads as {"mode":"refuse"}, today's behaviour, for every existing rule.
SET LOCAL lock_timeout = '5s';

ALTER TABLE transform_bindings ADD COLUMN write_back jsonb;

-- One recorded write into a generated folder. Nothing here ever changes a
-- generated file: a consumer (the binding's service, an admin) reads the
-- event and the captured bytes, changes the sources if it wants to, and
-- resolves it. seq is the feed cursor. item_id has no foreign key: purging
-- a node must not wait on this table; the reaper drops events whose item
-- is gone. binding_id goes NULL when the rule is deleted, and the reaper
-- then deletes the bytes and the row. object_key names captured bytes
-- (writebacks/<id>), owned by exactly one row here or in the held table.
CREATE TABLE transform_writebacks (
    id               uuid PRIMARY KEY,
    seq              bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    binding_id       uuid REFERENCES transform_bindings(id) ON DELETE SET NULL,
    item_id          uuid NOT NULL,
    folder_name      text NOT NULL,
    path             text NOT NULL CHECK (path <> ''),
    op               text NOT NULL CHECK (op IN ('put','delete','mkdir','move')),
    destination      text CHECK ((op = 'move') = (destination IS NOT NULL)),
    actor_id         uuid,
    token_id         uuid,
    surface          text NOT NULL CHECK (surface IN ('api','upload','webdav','mount')),
    mode             text NOT NULL CHECK (mode IN ('signal','capture')),
    size             bigint,
    sha256           text,
    mime             text,
    object_key       text UNIQUE CHECK (object_key LIKE 'writebacks/%'),
    base_sha256      text,
    state            text NOT NULL DEFAULT 'new'
                     CHECK (state IN ('new','claimed','applied','rejected','expired','superseded')),
    repeats          int NOT NULL DEFAULT 0,
    superseded_by    uuid,
    claimed_by       uuid,
    claimed_at       timestamptz,
    claim_expires_at timestamptz,
    resolved_by      uuid,
    resolved_at      timestamptz,
    note             text,
    result           jsonb,
    created_at       timestamptz NOT NULL DEFAULT now(),
    last_seen_at     timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    expires_at       timestamptz NOT NULL,
    CHECK ((state = 'claimed') = (claim_expires_at IS NOT NULL))
);
CREATE INDEX transform_writebacks_binding ON transform_writebacks (binding_id, seq);
CREATE INDEX transform_writebacks_item ON transform_writebacks (item_id, seq);
CREATE INDEX transform_writebacks_same ON transform_writebacks (binding_id, item_id, actor_id, lower(folder_name), lower(path), seq);
CREATE INDEX transform_writebacks_actor ON transform_writebacks (actor_id, created_at);
CREATE INDEX transform_writebacks_expiry ON transform_writebacks (expires_at);
CREATE INDEX transform_writebacks_claims ON transform_writebacks (claim_expires_at) WHERE state = 'claimed';
CREATE INDEX transform_writebacks_unbound ON transform_writebacks (id) WHERE binding_id IS NULL;

-- What a writer holds for a short while and nobody else sees: bytes on
-- their way in (an upload ticket, a stream), an app's temporary file
-- waiting for its rename, and recent names (a captured file, a new folder)
-- so the writer's own client finds what it just wrote. The reaper deletes
-- each row, and its bytes, after expires_at.
CREATE TABLE transform_writeback_held (
    id          uuid PRIMARY KEY,
    actor_id    uuid NOT NULL,
    binding_id  uuid REFERENCES transform_bindings(id) ON DELETE SET NULL,
    item_id     uuid NOT NULL,
    folder_name text NOT NULL,
    path        text NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('upload','temp','ghost','dir')),
    surface     text NOT NULL,
    event_id    uuid,
    object_key  text UNIQUE CHECK (object_key LIKE 'writebacks/%'),
    size        bigint NOT NULL DEFAULT 0,
    sha256      text,
    mime        text,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL
);
CREATE INDEX transform_writeback_held_path ON transform_writeback_held (actor_id, item_id, lower(folder_name), lower(path));
CREATE INDEX transform_writeback_held_expiry ON transform_writeback_held (expires_at);
