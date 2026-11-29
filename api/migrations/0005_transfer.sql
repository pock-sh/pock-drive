-- Robust transfer: resumable multipart uploads and exact-length zips.
--
-- part_size is fixed when an upload starts (it scales with the file so a
-- 5 TiB upload fits S3's 10,000 parts); fingerprint is the client's opaque
-- identity of the local file (name/size/mtime) so an interrupted upload can
-- be found again and resumed instead of restarted. crc32 is computed by the
-- worker alongside sha256; zip downloads need it up front to know their
-- exact length and to serve byte ranges.
ALTER TABLE versions ADD COLUMN part_size bigint;
ALTER TABLE versions ADD COLUMN fingerprint text CHECK (length(fingerprint) <= 200);
ALTER TABLE versions ADD COLUMN crc32 bigint CHECK (crc32 BETWEEN 0 AND 4294967295);

CREATE INDEX versions_pending ON versions (created_by, created_at) WHERE status = 'pending';
