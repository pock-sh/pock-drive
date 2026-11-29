-- Changes feed (core/changes.go): where each purged node was, so a token
-- limited to a folder (or a folder= feed) is told only about ids that were
-- inside that folder. ancestors holds every folder above the node and the
-- node itself, as node_paths did at the purge. Rows logged before this have
-- NULL and are never told to a scoped caller. purged_at gets an index for
-- the pruning chore. Additive: a nullable column, no default, so no rewrite.
SET LOCAL lock_timeout = '5s';

ALTER TABLE purged_grants ADD COLUMN ancestors uuid[];
CREATE INDEX purged_grants_purged_at ON purged_grants (purged_at);
