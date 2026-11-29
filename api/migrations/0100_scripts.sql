-- Scripts (docs/scripts.md): Lua files from a repository release that an
-- admin approves, version by version, with the rights each asks for. A
-- script acts as its own service account, only inside the folders it is
-- bound to, and only while DRIVE_SCRIPTS is on. New tables only; foreign
-- keys only to tables on main (users, nodes, grants). Nothing here is read
-- while the feature is off.
SET LOCAL lock_timeout = '5s';

-- A release bundle as an admin uploaded it, stored by its sha256 (overview
-- §4.15, R4, R7). Its bytes stay here so a run never depends on GitHub.
CREATE TABLE script_bundles (
    id          uuid PRIMARY KEY,
    sha256      text NOT NULL UNIQUE CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    repo        text NOT NULL CHECK (repo ~ '^[A-Za-z0-9_.-]{1,100}$'),
    tag         text,
    commit_sha  text CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    version     text,
    release     jsonb,
    files       jsonb NOT NULL,
    size        bigint NOT NULL,
    content     bytea NOT NULL CHECK (octet_length(content) <= 8388608),
    origin      text NOT NULL DEFAULT 'upload' CHECK (origin IN ('upload')),
    uploaded_by uuid REFERENCES users(id),
    uploaded_at timestamptz NOT NULL DEFAULT now()
);

-- A script is one path in one repository, stable across versions; its
-- principal (a service account no one can sign in as or make tokens for)
-- is its identity in every event it causes (overview R2).
CREATE TABLE scripts (
    id                  uuid PRIMARY KEY,
    source              text NOT NULL CHECK (source ~ '^[A-Za-z0-9_.-]{1,100}$'),
    path                text NOT NULL CHECK (length(path) BETWEEN 1 AND 300),
    principal_id        uuid NOT NULL UNIQUE REFERENCES users(id),
    owner_id            uuid REFERENCES users(id),
    approved_version_id uuid,
    revoked_at          timestamptz,
    revoked_by          uuid REFERENCES users(id),
    revoke_reason       text,
    created_by          uuid REFERENCES users(id),
    created_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source, path)
);

-- One exact content of a script in one bundle. A changed bundle is a new
-- version, even when the file is the same: what it reads beside it may
-- have changed.
CREATE TABLE script_versions (
    id          uuid PRIMARY KEY,
    script_id   uuid NOT NULL REFERENCES scripts(id),
    bundle_id   uuid NOT NULL REFERENCES script_bundles(id),
    sha256      text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    source      text NOT NULL CHECK (octet_length(source) <= 262144),
    declaration jsonb,
    problems    jsonb,
    state       text NOT NULL CHECK (state IN ('fetched', 'invalid', 'approved', 'superseded', 'rejected', 'revoked')),
    fetched_by  uuid REFERENCES users(id),
    fetched_at  timestamptz NOT NULL DEFAULT now(),
    decided_by  uuid REFERENCES users(id),
    decided_at  timestamptz,
    note        text,
    UNIQUE (script_id, bundle_id),
    CHECK (declaration IS NOT NULL OR state IN ('invalid', 'rejected'))
);
CREATE INDEX script_versions_script ON script_versions (script_id, fetched_at DESC);
ALTER TABLE scripts ADD CONSTRAINT scripts_approved_fk FOREIGN KEY (approved_version_id) REFERENCES script_versions(id);

-- The rights an admin granted a version: declared ones only, never wider.
CREATE TABLE script_grants (
    version_id uuid NOT NULL REFERENCES script_versions(id),
    right_name text NOT NULL,
    scope      text NOT NULL,
    granted_by uuid REFERENCES users(id),
    granted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (version_id, right_name, scope)
);

-- A script attached to a folder (it applies to the folder's subtree). The
-- binding gives the script's principal one grant on the folder (grant_id),
-- removed with the binding. version_id pins a version (overview R9); NULL
-- runs the script's approved version.
CREATE TABLE script_bindings (
    id           uuid PRIMARY KEY,
    script_id    uuid NOT NULL REFERENCES scripts(id),
    anchor_id    uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    version_id   uuid REFERENCES script_versions(id),
    grant_id     uuid REFERENCES grants(id) ON DELETE SET NULL,
    state        text NOT NULL DEFAULT 'on' CHECK (state IN ('on', 'paused')),
    state_reason text,
    state_by     uuid REFERENCES users(id),
    state_at     timestamptz,
    created_by   uuid REFERENCES users(id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (script_id, anchor_id)
);
CREATE INDEX script_bindings_anchor ON script_bindings (anchor_id);

-- One run of one entry point (overview §4.8). Inputs are kept without
-- secret fields and cut; host calls are kept as method, target and outcome,
-- never their values. wizard_run_id and release_id have no foreign key:
-- their tables come later in other ranges.
CREATE TABLE script_runs (
    id            uuid PRIMARY KEY,
    script_id     uuid NOT NULL REFERENCES scripts(id),
    version_id    uuid NOT NULL REFERENCES script_versions(id),
    binding_id    uuid REFERENCES script_bindings(id) ON DELETE SET NULL,
    release_id    uuid,
    trigger       text NOT NULL CHECK (trigger IN ('click', 'event', 'schedule', 'wizard', 'migration', 'reconcile')),
    dry_run       boolean NOT NULL DEFAULT false,
    wizard_run_id uuid,
    step_id       text,
    entry         text NOT NULL,
    folder_id     uuid,
    key           text NOT NULL,
    caller_id     uuid REFERENCES users(id),
    on_behalf_of  uuid REFERENCES users(id),
    depth         int NOT NULL DEFAULT 0,
    request_id    text CHECK (length(request_id) <= 100),
    state         text NOT NULL CHECK (state IN ('queued', 'held', 'running', 'waiting', 'succeeded', 'failed', 'needs_attention', 'cancelled', 'skipped')),
    attempts      int NOT NULL DEFAULT 0,
    input         jsonb,
    input_sha256  text,
    result        jsonb,
    -- The script held a beyond-caller right: its result is admins' only.
    result_private boolean NOT NULL DEFAULT false,
    -- Folders the run made and revealed to the person who clicked
    -- ([{id, name, uri}], drive.reveal), those they could open at its end.
    revealed      jsonb NOT NULL DEFAULT '[]',
    error         jsonb,
    log           jsonb NOT NULL DEFAULT '[]',
    log_dropped   int NOT NULL DEFAULT 0,
    calls         jsonb NOT NULL DEFAULT '[]',
    -- Each writing host call, appended as it happens (seq, method, target,
    -- outcome, the node it made or found, when): what a run changed stays
    -- on its record (and so with caller_id) even if the run never ends.
    writes        jsonb NOT NULL DEFAULT '[]',
    counts        jsonb NOT NULL DEFAULT '{}',
    peak_rss_kib  int,
    duration_ms   int,
    change_set_id uuid,
    lease_owner   text,
    lease_until   timestamptz,
    queued_at     timestamptz NOT NULL DEFAULT now(),
    started_at    timestamptz,
    finished_at   timestamptz,
    UNIQUE (caller_id, request_id)
);
CREATE INDEX script_runs_binding ON script_runs (binding_id, queued_at DESC);
CREATE INDEX script_runs_script ON script_runs (script_id, queued_at DESC);
CREATE INDEX script_runs_live ON script_runs (lease_until) WHERE state IN ('queued', 'running');
-- One click run in flight per person, across replicas (RunScriptAction).
CREATE INDEX script_runs_caller_running ON script_runs (caller_id) WHERE state = 'running';
