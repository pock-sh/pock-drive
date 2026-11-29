SET LOCAL lock_timeout = '5s';

-- External review 2026-11, finding G: a hook delivery is admitted under one
-- approved version and its filter, and may run under another. Each delivery
-- records the version and the filter (the hook's `where`, as declared) it
-- was admitted under; at run time the hook as now approved is evaluated
-- again, and a delivery its filter no longer admits is skipped visibly
-- (reason filter_changed). Null on deliveries queued before this
-- migration: those are evaluated against the current version only.
ALTER TABLE script_deliveries ADD COLUMN version_id uuid REFERENCES script_versions(id) ON DELETE SET NULL;
ALTER TABLE script_deliveries ADD COLUMN filter jsonb;
