SET LOCAL lock_timeout = '5s';

-- Deferred processing (core/deferred.go, docs/api.md "Deferred processing"):
-- an uploader with the defer_processing capability can ask, per upload, for
-- its background work (extract, previews, text, embed) to wait behind
-- everything else ('deferred'), or not to run at all until someone opens the
-- file ('none'). NULL is normal. 'none' becomes NULL when the file is
-- processed on demand; 'deferred' stays (the jobs carry the priority).
-- Adding a nullable column without a default rewrites nothing; the check is
-- NOT VALID so it scans nothing either (every existing row is NULL anyway).
ALTER TABLE versions ADD COLUMN IF NOT EXISTS processing text;
ALTER TABLE versions ADD CONSTRAINT versions_processing_check CHECK (processing IN ('deferred', 'none')) NOT VALID;

-- Deferred jobs wait until uploads into their folder have gone quiet, then
-- run as a batch. One row per destination folder, written once per deferred
-- upload (never one per job): quiet_until is pushed back by every deferred
-- upload into the folder; waiting_since is when its oldest still-waiting
-- deferred upload landed (NULL once the worker found nothing left), so a
-- folder that never goes quiet is still taken up after the ceiling (6 h).
-- No foreign key: a folder purged from the trash leaves jobs whose versions
-- are gone, which the worker claims and skips as before.
CREATE TABLE IF NOT EXISTS deferred_folders (
    folder_id     uuid PRIMARY KEY,
    quiet_until   timestamptz NOT NULL,
    waiting_since timestamptz
);
CREATE INDEX IF NOT EXISTS deferred_folders_waiting ON deferred_folders (waiting_since) WHERE waiting_since IS NOT NULL;
