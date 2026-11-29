-- Archive tiers: files nobody is using move to cheaper storage. object_tiers
-- is what the drive believes and enforces, keyed by object because several
-- version rows can share an object_key; no row means Standard. A request only
-- writes a row, the chores do the rest: confirmed_at IS NULL means "not pushed
-- to storage yet". Policy columns on folder_policies (NULL inherits, 0 means
-- never), the two site defaults in settings (0 on install), and nodes.read_at,
-- the last time a file's content was read, which the per-folder clock counts
-- from.
--
-- The runner wraps each file in one transaction, so SET LOCAL holds for all of
-- it. Behind a long transaction the ALTERs below would queue for their locks
-- and stall every query on these tables; give up after 5s instead (the
-- migration rolls back and the next start retries).
SET LOCAL lock_timeout = '5s';

CREATE TABLE object_tiers (
    object_key           text PRIMARY KEY,
    tier                 text NOT NULL CHECK (tier IN ('archive', 'deep')),
    reason               text NOT NULL CHECK (reason IN ('policy', 'manual')),
    set_at               timestamptz NOT NULL DEFAULT now(),
    set_by               uuid REFERENCES users(id),
    confirmed_class      text,
    confirmed_at         timestamptz,
    restore_status       text CHECK (restore_status IN ('requested', 'ready')),
    restore_requested_at timestamptz,
    restore_requested_by uuid REFERENCES users(id),
    restore_expires_at   timestamptz,
    restore_days         int,
    restore_speed        text CHECK (restore_speed IN ('standard', 'bulk'))
);
CREATE INDEX object_tiers_unsynced ON object_tiers (set_at) WHERE confirmed_at IS NULL;
CREATE INDEX object_tiers_restoring ON object_tiers (restore_status) WHERE restore_status IS NOT NULL;

ALTER TABLE folder_policies
    ADD COLUMN archive_after_days int CHECK (archive_after_days BETWEEN 0 AND 36500),
    ADD COLUMN deep_archive_after_days int CHECK (deep_archive_after_days BETWEEN 0 AND 36500);

ALTER TABLE nodes ADD COLUMN read_at timestamptz;

-- Both site defaults start at 0 (never): switching the feature on moves nothing
-- until a person picks a number (the rollout sets archive to 30 from the admin
-- settings page once the first file has been proven by hand).
INSERT INTO settings (key, value) VALUES ('archive_after_days', '0'), ('deep_archive_after_days', '0')
ON CONFLICT DO NOTHING;
