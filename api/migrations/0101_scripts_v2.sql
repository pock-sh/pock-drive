-- Scripting v2 foundation (docs/scripts-v2-spec.md §6.5, workstream F0):
-- narrowed rights, the binder check's override flag, chains of runs with
-- their budgets, previews' plans, and nested action calls. Additive only;
-- nothing here is read while DRIVE_SCRIPTS is off.
SET LOCAL lock_timeout = '5s';
ALTER TABLE script_grants   ADD COLUMN only_values text[] NOT NULL DEFAULT '{}';
ALTER TABLE script_bindings ADD COLUMN bound_with_override boolean NOT NULL DEFAULT false;
-- Why a binding is paused, as a code (needs_rebind, admin); state_reason
-- keeps the words (spec §6.1 lists it; Rulings F0).
ALTER TABLE script_bindings ADD COLUMN paused_reason_code text CHECK (paused_reason_code IN ('needs_rebind', 'admin'));

CREATE TABLE script_chains (
    id          uuid PRIMARY KEY,
    root_kind   text NOT NULL CHECK (root_kind IN ('click', 'event', 'schedule')),
    root_run_id uuid,                          -- set after the root run row exists
    person_id   uuid REFERENCES users(id),     -- null for runs with no person
    event_id    bigint,                        -- the event that started it (hooks)
    runs        int NOT NULL DEFAULT 0,
    writes      int NOT NULL DEFAULT 0,
    run_ms      int NOT NULL DEFAULT 0,
    max_depth   int NOT NULL DEFAULT 0,
    limited     text CHECK (limited IN ('depth', 'runs', 'writes', 'time')),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX script_chains_created ON script_chains (created_at DESC);
CREATE INDEX script_chains_limited ON script_chains (created_at DESC) WHERE limited IS NOT NULL;

ALTER TABLE script_runs ADD COLUMN chain_id       uuid REFERENCES script_chains(id) ON DELETE SET NULL;
ALTER TABLE script_runs ADD COLUMN parent_run_id  uuid REFERENCES script_runs(id) ON DELETE SET NULL;
ALTER TABLE script_runs ADD COLUMN cause_event_id bigint;
ALTER TABLE script_runs ADD COLUMN delivery_id    uuid;  -- no FK: script_deliveries is 0103
ALTER TABLE script_runs ADD COLUMN plan           jsonb;
CREATE INDEX script_runs_chain ON script_runs (chain_id) WHERE chain_id IS NOT NULL;
-- 'call' joins the triggers: drop and re-add the CHECK by name (the name
-- Postgres gave 0100's column CHECK).
ALTER TABLE script_runs DROP CONSTRAINT script_runs_trigger_check;
ALTER TABLE script_runs ADD CONSTRAINT script_runs_trigger_check
    CHECK (trigger IN ('click', 'event', 'schedule', 'call', 'wizard', 'migration', 'reconcile')) NOT VALID;
ALTER TABLE script_runs VALIDATE CONSTRAINT script_runs_trigger_check;
