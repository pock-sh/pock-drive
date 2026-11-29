-- The body a webhook delivery sends, fixed when the delivery is made: every
-- retry sends the same bytes, never the item's later name or place.
-- Nullable without a default: a catalogue-only change, nothing rewritten.
-- Deliveries made before this have none and get theirs on their next try.
SET LOCAL lock_timeout = '5s';

ALTER TABLE webhook_deliveries ADD COLUMN payload bytea;
