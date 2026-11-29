-- Write-backs, after review (docs/transforms.md, "Write-backs"). Both
-- tables are new in 0031, so on a live database they are small (empty
-- where 0031 and this file apply together): nothing here is slow.
SET LOCAL lock_timeout = '5s';

-- seq is the feed position. It used to be taken at insert, so events could
-- commit out of seq order and a reader following the cursor could skip one
-- for good. The code now takes it from this sequence under one advisory
-- lock held until commit (core.writeBackSeq), and takes a new one when an
-- event becomes new again (its claim ran out), so a follower sees it again.
-- It continues past every seq 0031 handed out, rows since deleted
-- included: a consumer's cursor may already be past them.
CREATE SEQUENCE transform_writeback_seq;
SELECT setval('transform_writeback_seq', greatest(
    coalesce(pg_sequence_last_value(pg_get_serial_sequence('transform_writebacks', 'seq')::regclass), 0),
    coalesce((SELECT max(seq) FROM transform_writebacks), 0)) + 1, false);
ALTER TABLE transform_writebacks ALTER COLUMN seq DROP IDENTITY;

-- Held rows: "gone" hides a generated name its writer renamed or deleted
-- away; upload_id is a multipart upload under way, aborted by the reaper
-- if its process stops; size is reserved against the rule's quota from
-- the moment a body is admitted (sha256 is NULL until its bytes are in).
ALTER TABLE transform_writeback_held ADD COLUMN upload_id text;
ALTER TABLE transform_writeback_held DROP CONSTRAINT transform_writeback_held_kind_check,
    ADD CONSTRAINT transform_writeback_held_kind_check CHECK (kind IN ('upload','temp','ghost','dir','gone'));
CREATE INDEX transform_writeback_held_binding ON transform_writeback_held (binding_id, expires_at);
