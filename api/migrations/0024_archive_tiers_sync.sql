-- Archive tiers, sync bookkeeping. The storage sync chore used to scan every
-- row whose reported class differed from its tier, so a row that kept failing
-- sat at the head of each batch and rows waiting for storage to move them
-- were re-checked every minute. attempted_at is when the chore last tried a
-- row (success or not) and settled is true once storage reports the class
-- that matches the row's tier; the chore works only on unsettled rows, oldest
-- attempt first, and backs off per row.
--
-- release_after marks a watch: the drive untagged the object (storage held it
-- in Standard, or there was nothing to restore) but keeps the row until then,
-- in case storage moves the object anyway (lifecycle may already have chosen
-- it). While storage reports STANDARD the row neither blocks nor shows; if
-- storage reports an archive class it becomes an ordinary row of that tier;
-- after release_after with storage still in STANDARD it is deleted. Added with
-- IF NOT EXISTS: databases that applied this file before the column existed
-- get it by hand with the same statement.
--
-- The runner wraps each file in one transaction, so SET LOCAL holds for all of
-- it; give up after 5s rather than queue behind a long transaction.
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_tiers
    ADD COLUMN attempted_at timestamptz,
    ADD COLUMN settled boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS release_after timestamptz;

UPDATE object_tiers SET settled = true
WHERE confirmed_class = CASE tier WHEN 'archive' THEN 'GLACIER_IR' ELSE 'DEEP_ARCHIVE' END;

CREATE INDEX object_tiers_unsettled ON object_tiers (attempted_at NULLS FIRST) WHERE NOT settled;
DROP INDEX object_tiers_unsynced;
