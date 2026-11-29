SET LOCAL lock_timeout = '5s';

-- The event call tree (external review 2026-11): each run, delivery and
-- event a run caused carries the ordered ancestry that led to it (hops:
-- binding, trigger, entry, event type, run id, hop number). Admins and the
-- executor read it; it is never in an event's payload or client data, so
-- no folder member, webhook, activity feed or stream sees it.
ALTER TABLE script_runs ADD COLUMN lineage jsonb;
ALTER TABLE script_deliveries ADD COLUMN lineage jsonb;
CREATE TABLE script_event_lineage (
    event_seq  bigint PRIMARY KEY,           -- events.seq of an event a run caused
    run_id     uuid NOT NULL,                -- the run that caused it
    lineage    jsonb NOT NULL,               -- that run's lineage, itself last
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX script_event_lineage_created ON script_event_lineage (created_at);

-- A reentrant hook may come back this many times in one ancestry.
ALTER TABLE script_subscriptions ADD COLUMN max_repeats int NOT NULL DEFAULT 1;

-- Deliveries per chain and depth (the fan-out cap).
CREATE INDEX script_deliveries_chain_depth ON script_deliveries (chain_id, depth) WHERE chain_id IS NOT NULL;

-- Two more reasons a chain was cut: a fan-out, a loop.
ALTER TABLE script_chains DROP CONSTRAINT script_chains_limited_check;
ALTER TABLE script_chains ADD CONSTRAINT script_chains_limited_check
    CHECK (limited IN ('depth', 'runs', 'writes', 'time', 'fanout', 'loop')) NOT VALID;
ALTER TABLE script_chains VALIDATE CONSTRAINT script_chains_limited_check;
