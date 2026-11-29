-- Managed files: generated output (the compliance PDFs, say) that one
-- integration keeps up to date. While a file is managed only its manager may
-- replace, rename, move or trash it; anyone who can manage the file can force
-- past that (recorded) or release it. See internal/core/managed.go.
--
-- The lock is on the token's owner, not its secret: for a service account any
-- of its tokens is the manager (so rotating the token changes nothing); for a
-- personal token it is that token record, which another token of the same
-- person takes over only by claiming it again (a rotated CI token).
ALTER TABLE nodes
  ADD COLUMN managed_by_user_id uuid REFERENCES users (id),
  ADD COLUMN managed_by_token_id uuid REFERENCES api_tokens (id),
  ADD COLUMN managed_at timestamptz;

CREATE INDEX nodes_managed ON nodes (managed_by_user_id) WHERE managed_by_user_id IS NOT NULL;
