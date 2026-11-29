-- Nucleus use through /mcp/nucleus is recorded in events with data.via = 'mcp'
-- and data.nucleus_account. The admin's Nucleus view and the read endpoint for
-- nucleus-admin group those by account over the last days; this keeps that off
-- the whole event log. Partial, so it costs nothing for other events.
--
-- A plain CREATE INDEX blocks inserts into events while it scans the table,
-- and the runner's transaction rules out CONCURRENTLY. On a database with a
-- large event log, build it by hand first with the same definition and
-- CREATE INDEX CONCURRENTLY; this then does nothing (production: done before
-- this file was deployed).
SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS events_nucleus_mcp ON events ((data->>'nucleus_account'), at DESC) WHERE data->>'via' = 'mcp';
