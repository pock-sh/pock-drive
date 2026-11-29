-- migrate: no-transaction
-- The trigram index over drive_fold(name) (0044) for the name passes' LIKE.
-- Built concurrently: writes to nodes go on during the build. The migrator
-- runs this file outside a transaction (db.NoTxDirective), records it only
-- once the build succeeded, and drops an INVALID index a failed or killed
-- build left before building again. Search does not depend on it for
-- correctness, only for speed.
CREATE INDEX CONCURRENTLY IF NOT EXISTS nodes_name_fold_trgm ON nodes USING gin (drive_fold(name) gin_trgm_ops) WHERE trashed_at IS NULL;
