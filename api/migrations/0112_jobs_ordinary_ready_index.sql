-- migrate: no-transaction
-- Deferred processing (0110): the ordinary pool's claim skips deferred jobs.
-- Read off the primary key, it would step over every waiting deferred job
-- (tens of thousands during a big render) on each claim; this partial index
-- holds only the queued jobs it may take, in claim order. Built concurrently:
-- jobs are written all the time.
CREATE INDEX CONCURRENTLY IF NOT EXISTS jobs_ordinary_ready ON jobs (id) WHERE status = 'queued' AND (payload->>'priority') IS DISTINCT FROM 'deferred';
