-- Following the event log by seq (core.eventHorizon). seq comes from a
-- sequence, taken when the event is inserted, so events can commit out of
-- seq order: a reader that moved its cursor past a seq whose transaction
-- was still open skipped that event for good. A reader now reads only up
-- to a horizon every transaction holding a smaller seq has finished
-- (committed or not), which it learns from the transaction ids still
-- running. For that, an event's transaction must have its id before it
-- takes its seq: this default takes the id first (most already have one).
-- Both writers (core.emit and the worker's events.emit) use the default.
SET LOCAL lock_timeout = '5s';

CREATE FUNCTION events_next_seq() RETURNS bigint LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    PERFORM pg_current_xact_id();
    RETURN nextval('events_seq_seq');
END $$;

ALTER TABLE events ALTER COLUMN seq SET DEFAULT events_next_seq();
