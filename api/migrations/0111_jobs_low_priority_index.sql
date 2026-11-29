-- migrate: no-transaction
-- Deferred processing (0110): the worker's claim of a folder's deferred jobs
-- (status, priority, folder, then oldest), its count of deferred jobs running
-- (the cap) and the API's count of on-demand jobs waiting (the promotion cap)
-- all read this small partial index, never the whole queue. Built
-- concurrently: jobs are written all the time.
CREATE INDEX CONCURRENTLY IF NOT EXISTS jobs_low_priority ON jobs (status, (payload->>'priority'), (payload->>'folder'), id) WHERE status IN ('queued', 'running') AND payload->>'priority' IN ('deferred', 'promoted');
