-- Tags: hierarchical labels (`model.category.chair`) and properties
-- (`model.constructor:Vitra`) on nodes, with namespace rules for who may write
-- which names, and saved-search columns for tag filters, table columns and
-- group-by. Syntax lives in internal/core/tags_syntax.go.
--
-- value_key is lower(value) so values compare case-insensitively while the
-- typed form is kept; num is set when the value is a finite decimal.
--
-- The runner wraps each file in one transaction, so SET LOCAL holds for all of
-- it. Behind a long transaction the ALTERs below would queue for their locks
-- and stall every query on these tables; give up after 5s instead (the
-- migration rolls back and the next start retries).
SET LOCAL lock_timeout = '5s';

CREATE TABLE tags (
    node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    name        text NOT NULL,
    value       text NOT NULL DEFAULT '',      -- '' = label
    value_key   text NOT NULL DEFAULT '',      -- lower(value)
    num         double precision,              -- set when value is a number
    set_by      uuid REFERENCES users(id),
    token_id    uuid REFERENCES api_tokens(id) ON DELETE SET NULL,
    channel     text NOT NULL,                 -- web | api | mcp | mount | system
    source      text NOT NULL,                 -- person | model | integration | auto
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, name, value_key)
);
CREATE INDEX tags_name ON tags (name text_pattern_ops, value_key);
CREATE INDEX tags_num ON tags (name, num) WHERE num IS NOT NULL;
CREATE INDEX tags_value_trgm ON tags USING gin (value_key gin_trgm_ops);
-- Keyword search finds nodes by a tag's value or its name's last segment
-- (core/tags_query.go tagWordNodes; the expression must match it exactly).
CREATE INDEX tags_value ON tags (value_key) WHERE value_key <> '';
CREATE INDEX tags_last_segment ON tags (regexp_replace(name, '^.*\.', ''));
-- Autocomplete: a last segment holding the typed words, or near them
-- (core/tags_vocab.go TagSearch; the same expression).
CREATE INDEX tags_last_segment_trgm ON tags USING gin (regexp_replace(name, '^.*\.', '') gin_trgm_ops);
-- Autocomplete: a typed middle segment (`furniture`, `category.furniture`).
CREATE INDEX tags_name_trgm ON tags USING gin (name gin_trgm_ops);

CREATE TABLE tag_rules (
    prefix       text PRIMARY KEY,             -- a tag name; covers it and everything below
    write        text NOT NULL DEFAULT 'anyone' CHECK (write IN ('anyone','admins','service')),
    service_id   uuid REFERENCES users(id) ON DELETE CASCADE,  -- when write = 'service'
    single       boolean NOT NULL DEFAULT false,
    description  text NOT NULL DEFAULT '',
    updated_by   uuid REFERENCES users(id),
    updated_at   timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE saved_searches
    ADD COLUMN tags text[] NOT NULL DEFAULT '{}',      -- tag filters, as written
    ADD COLUMN columns text[] NOT NULL DEFAULT '{}',   -- tag names shown as columns
    ADD COLUMN group_by text NOT NULL DEFAULT '';      -- tag name to group/board by

-- Tags an upload asked for at start, applied as `add` when it completes.
ALTER TABLE versions ADD COLUMN upload_tags text[] NOT NULL DEFAULT '{}';
