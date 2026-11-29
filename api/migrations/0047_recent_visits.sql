-- Each person's own "Recently opened": what they opened in the drive's web
-- app (a folder page shown, a file previewed). Private to them: nobody else,
-- admins included, reads it through the API, and it emits no events.
-- One row per person and item. score is the visit count decaying with a
-- 7-day half-life as of scored_at (frecency, core/visits.go); visits counts
-- opens at most once per 30 minutes. Kept to the 200 best per person.
SET LOCAL lock_timeout = '5s';

CREATE TABLE recent_visits (
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    node_id    uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    visited_at timestamptz NOT NULL DEFAULT now(),
    visits     int NOT NULL DEFAULT 1,
    score      double precision NOT NULL DEFAULT 1,
    scored_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, node_id)
);
CREATE INDEX recent_visits_user ON recent_visits (user_id, visited_at DESC);
-- Purging a node deletes its rows here (ON DELETE CASCADE): without this
-- index every purge from the trash would scan the whole table.
CREATE INDEX recent_visits_node ON recent_visits (node_id);

-- Per person: when their history was filled once from their own last 90
-- days of web activity, and whether they paused it.
CREATE TABLE recent_visit_prefs (
    user_id   uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    seeded_at timestamptz,
    paused    boolean NOT NULL DEFAULT false
);
