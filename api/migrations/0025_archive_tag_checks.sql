-- Archive tiers, tag checks. A tier tag on an object the drive has no row for
-- is moved by lifecycle while the drive believes the file readable. The chores
-- take such a tag off themselves, but a process killed between writing the tag
-- (or deleting the row) and that cleanup leaves it behind. Each operation that
-- can do so notes the object here first and removes its own note when it has
-- finished; a note that outlives its operation is settled by the sync chore
-- (the tag comes off if the drive has no ordinary row for the object).
SET LOCAL lock_timeout = '5s';

CREATE TABLE object_tier_checks (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    object_key text NOT NULL,
    noted_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX object_tier_checks_noted ON object_tier_checks (noted_at);
