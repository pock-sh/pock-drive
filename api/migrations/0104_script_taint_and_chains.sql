SET LOCAL lock_timeout = '5s';

-- Scripting v2, review A (store laundering): a remembered value written by a
-- tainted run (one holding drive.read_beyond_caller, or called by one) is
-- read back only by tainted runs, and is cleared when an approval drops the
-- beyond-read right (docs/scripts.md, "Taint").
ALTER TABLE script_store ADD COLUMN beyond boolean NOT NULL DEFAULT false;

-- Review B (chain budgets): a hook's delivery in a chain is counted against
-- the chain's runs when it is queued; one past them is queued all the same
-- and its run refused at start (skipped, chain_limit), so the cut shows on
-- the run records.
ALTER TABLE script_deliveries ADD COLUMN over_runs boolean NOT NULL DEFAULT false;

-- Review B (run_started once per delivery): a delivery's attempt asks
-- whether an earlier one started a run.
CREATE INDEX script_runs_delivery ON script_runs (delivery_id) WHERE delivery_id IS NOT NULL;
