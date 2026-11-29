-- A SHA-256 a client sends when it completes an upload (core/checksum.go).
-- claimed_sha256 is the client's value as sent; checksum_state is its fate:
-- 'verified' (the bytes match: checked at complete, or by the worker),
-- 'claimed' (too large to check at complete; the worker will) or
-- 'mismatch'. NULL when no checksum was sent. versions.sha256 stays the
-- server's own (set from the bytes, or a verified claim) and is the only one
-- the upload pre-check trusts. Additive: two nullable columns, no default,
-- no constraint (validated in code), so no table rewrite or scan.
SET LOCAL lock_timeout = '5s';

ALTER TABLE versions ADD COLUMN claimed_sha256 text;
ALTER TABLE versions ADD COLUMN checksum_state text;
