-- Scripting v2 automation (docs/scripts-v2-spec.md §5, workstream F2):
-- the event namespaces repositories claim, the hooks and schedules of
-- each binding, and the deliveries that run them. Additive only; nothing
-- here is written while DRIVE_SCRIPTS_AUTOMATION is off, except the
-- subscriptions (a binding's declared hooks and schedules), which are kept
-- in step with approvals so that turning automation on later finds them.
SET LOCAL lock_timeout = '5s';

CREATE TABLE script_event_namespaces (
    namespace  text PRIMARY KEY CHECK (namespace ~ '^[a-z][a-z0-9_]{0,29}$'),
    source     text NOT NULL,
    claimed_by uuid REFERENCES users(id),
    claimed_at timestamptz NOT NULL DEFAULT now()
);

-- One row per binding and hook or schedule of the version the binding runs,
-- rebuilt on approve and bind (syncSubscriptions).
CREATE TABLE script_subscriptions (
    id           uuid PRIMARY KEY,
    binding_id   uuid NOT NULL REFERENCES script_bindings(id) ON DELETE CASCADE,
    version_id   uuid NOT NULL REFERENCES script_versions(id),
    kind         text NOT NULL CHECK (kind IN ('on', 'every')),
    name         text NOT NULL,                 -- the event type, or the schedule's name
    event_type   text,                          -- kind 'on'
    filter       jsonb NOT NULL DEFAULT '{}',   -- compiled where (S-12)
    reentrant    boolean NOT NULL DEFAULT false,
    cron         text,                          -- kind 'every'
    tz           text,
    next_at      timestamptz,
    missed_ticks int NOT NULL DEFAULT 0,
    skipped_self bigint NOT NULL DEFAULT 0,
    skipped_paused bigint NOT NULL DEFAULT 0,
    -- Events not queued because the binding's backlog was full (the
    -- deliveries are kept as skipped rows, reason backlog), and when it
    -- last fell behind so (Admin › Scripts › Automation shows it).
    dropped        bigint NOT NULL DEFAULT 0,
    fell_behind_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (binding_id, kind, name),
    CHECK ((kind = 'on') = (event_type IS NOT NULL)),
    CHECK ((kind = 'every') = (cron IS NOT NULL AND tz IS NOT NULL))
);
CREATE INDEX script_subscriptions_type ON script_subscriptions (event_type) WHERE kind = 'on';
CREATE INDEX script_subscriptions_due  ON script_subscriptions (next_at)    WHERE kind = 'every';

-- event_id and event_seq both hold the event's seq (events.id is a uuid;
-- the automation tables name an event by its place in the log).
CREATE TABLE script_deliveries (
    id              uuid PRIMARY KEY,
    subscription_id uuid NOT NULL REFERENCES script_subscriptions(id) ON DELETE CASCADE,
    binding_id      uuid NOT NULL REFERENCES script_bindings(id) ON DELETE CASCADE,
    event_id        bigint,                     -- hooks
    event_seq       bigint,                     -- ordering per binding
    tick_at         timestamptz,                -- schedules
    missed_ticks    int NOT NULL DEFAULT 0,
    chain_id        uuid REFERENCES script_chains(id) ON DELETE SET NULL,
    depth           int NOT NULL DEFAULT 0,
    state           text NOT NULL DEFAULT 'queued'
                    CHECK (state IN ('queued', 'running', 'succeeded', 'dead', 'skipped', 'cancelled')),
    reason          text,                       -- skipped/cancelled: chain_limit, too_old, admin, binding_gone, backlog, unreadable
    attempts        int NOT NULL DEFAULT 0,
    next_at         timestamptz NOT NULL DEFAULT now(),
    lease_owner     text,
    lease_until     timestamptz,
    last_run_id     uuid REFERENCES script_runs(id) ON DELETE SET NULL,
    last_error      jsonb,
    created_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    UNIQUE (subscription_id, event_id),
    UNIQUE (subscription_id, tick_at),
    CHECK ((event_id IS NULL) <> (tick_at IS NULL))
);
CREATE INDEX script_deliveries_claim ON script_deliveries (next_at, event_seq) WHERE state = 'queued';
CREATE UNIQUE INDEX script_deliveries_one_running ON script_deliveries (binding_id) WHERE state = 'running';
CREATE INDEX script_deliveries_dead ON script_deliveries (created_at DESC) WHERE state = 'dead';
CREATE INDEX script_deliveries_binding ON script_deliveries (binding_id, created_at DESC);
CREATE INDEX script_deliveries_queued_binding ON script_deliveries (binding_id) WHERE state = 'queued';

-- Fairness and the per-binding rate (workstream F2): the executor serves
-- the binding served least recently first, and starts at most a fixed
-- number of a binding's deliveries a minute, so one busy folder can't
-- starve the others.
CREATE TABLE script_automation_bindings (
    binding_id      uuid PRIMARY KEY REFERENCES script_bindings(id) ON DELETE CASCADE,
    last_started_at timestamptz,
    window_start    timestamptz NOT NULL DEFAULT now(),
    window_runs     int NOT NULL DEFAULT 0
);
