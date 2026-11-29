-- Notifications (docs/guide-notifications.md): a per-person inbox behind the
-- bell, fed by a queue written in the same transaction as the change it is
-- about (exactly once with that change, never ahead of it), plus link upload
-- sessions so one client batch is one notification. Additive only: new
-- tables, and one nullable column on share_links.
SET LOCAL lock_timeout = '5s';

-- "Who is this link for?": shown on every notification about the link.
ALTER TABLE share_links ADD COLUMN label text CHECK (label IS NULL OR char_length(label) <= 120);

-- One visitor's run of uploads through one upload link, issued by the server
-- (bound to the link and the visitor key) and finished by the upload page or,
-- after 15 quiet minutes, by a chore.
CREATE TABLE link_upload_sessions (
    id                   uuid PRIMARY KEY,
    link_id              uuid NOT NULL REFERENCES share_links(id) ON DELETE CASCADE,
    node_id              uuid NOT NULL,             -- the link's folder (no FK, like events)
    visitor              text NOT NULL,             -- visitorKey; never returned
    visitor_no           int  NOT NULL,             -- stable per link and visitor: "Visitor 3"
    member_id            uuid REFERENCES users(id) ON DELETE SET NULL,
    given_name           text CHECK (given_name IS NULL OR char_length(given_name) <= 80),
    contact_email        text,                      -- unused until a receipt feature exists
    place                jsonb,
    agent                text NOT NULL DEFAULT '',
    files_started        int NOT NULL DEFAULT 0,
    files_done           int NOT NULL DEFAULT 0,
    files_aborted        int NOT NULL DEFAULT 0,
    bytes_done           bigint NOT NULL DEFAULT 0,
    client_claimed_files int,
    started_at           timestamptz NOT NULL DEFAULT now(),
    last_activity_at     timestamptz NOT NULL DEFAULT now(),
    last_file_at         timestamptz,
    finished_at          timestamptz,
    ended_by             text CHECK (ended_by IN ('client', 'idle', 'revoked'))
);
CREATE INDEX link_upload_sessions_link ON link_upload_sessions (link_id, started_at DESC);
CREATE INDEX link_upload_sessions_visitor ON link_upload_sessions (link_id, visitor);
CREATE INDEX link_upload_sessions_open ON link_upload_sessions (last_activity_at) WHERE finished_at IS NULL;

-- The files of a session, one per upload (version) started in it. No FK to
-- versions: an abandoned upload's pending version is reaped.
CREATE TABLE link_upload_session_files (
    version_id uuid PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES link_upload_sessions(id) ON DELETE CASCADE,
    node_id    uuid NOT NULL,
    state      text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'aborted')),
    size       bigint NOT NULL DEFAULT 0,
    at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX link_upload_session_files_session ON link_upload_session_files (session_id, at);

-- Work for the consumer (core.ProcessNotifications). Rows live seconds.
CREATE TABLE notification_queue (
    id         bigserial PRIMARY KEY,
    kind       text NOT NULL,
    event_id   uuid,
    recipients uuid[],                         -- direct raises; NULL = from subscriptions
    actor_id   uuid,
    link_id    uuid,
    node_id    uuid,
    session_id uuid,
    payload    jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Who is told about what. A person subscribes themselves, or someone who
-- manages the link adds them (added_by); either way only the subscriber's
-- own access decides what reaches them.
CREATE TABLE notification_subscriptions (
    id          uuid PRIMARY KEY,
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        text NOT NULL,
    link_id     uuid REFERENCES share_links(id) ON DELETE CASCADE,
    node_id     uuid REFERENCES nodes(id) ON DELETE CASCADE,
    subtree     boolean NOT NULL DEFAULT false,
    level       text NOT NULL DEFAULT 'all',
    delivery    text NOT NULL DEFAULT 'instant' CHECK (delivery IN ('instant', 'daily')),
    muted_until timestamptz,
    added_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    reason      text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK ((link_id IS NULL) <> (node_id IS NULL))
);
CREATE UNIQUE INDEX notification_subscriptions_unique ON notification_subscriptions (user_id, kind, coalesce(link_id, node_id));
CREATE INDEX notification_subscriptions_link ON notification_subscriptions (link_id) WHERE link_id IS NOT NULL;
CREATE INDEX notification_subscriptions_node ON notification_subscriptions (node_id) WHERE node_id IS NOT NULL;

-- One row per person and merged burst (a link upload session, a share).
CREATE TABLE notifications (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind            text NOT NULL,
    group_key       text NOT NULL,
    node_id         uuid,                      -- subject (no FK, like events)
    link_id         uuid,
    session_id      uuid,
    actor_kind      text NOT NULL,             -- user | link | system
    actor_id        uuid,
    payload         jsonb NOT NULL DEFAULT '{}', -- ids and codes, never names of other items
    item_count      int NOT NULL DEFAULT 0,
    total_bytes     bigint NOT NULL DEFAULT 0,
    stage           text NOT NULL DEFAULT 'open', -- open | finished | stopped (link.upload)
    reason          text NOT NULL,
    subscription_id uuid,                      -- no FK: "why" outlives an unsubscribe
    count_at_read   int,
    muted           boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    first_at        timestamptz NOT NULL DEFAULT now(),
    last_at         timestamptz NOT NULL DEFAULT now(),
    seen_at         timestamptz,
    read_at         timestamptz,
    archived_at     timestamptz,               -- Done
    snooze_until    timestamptz,
    settled_at      timestamptz
);
CREATE INDEX notifications_inbox ON notifications (user_id, last_at DESC, id) WHERE archived_at IS NULL;
CREATE INDEX notifications_done ON notifications (user_id, last_at DESC, id) WHERE archived_at IS NOT NULL;
CREATE INDEX notifications_unseen ON notifications (user_id) WHERE seen_at IS NULL AND archived_at IS NULL;
CREATE INDEX notifications_group ON notifications (user_id, kind, group_key) WHERE read_at IS NULL;
CREATE UNIQUE INDEX notifications_session ON notifications (user_id, session_id) WHERE session_id IS NOT NULL;
CREATE INDEX notifications_link_rate ON notifications (user_id, link_id, created_at) WHERE link_id IS NOT NULL;
CREATE INDEX notifications_age ON notifications (last_at);
CREATE INDEX notifications_snoozed ON notifications (snooze_until) WHERE snooze_until IS NOT NULL;

-- The items a notification covers (one per file for link uploads). A queue
-- row processed twice adds nothing: (user_id, event_id) is unique.
CREATE TABLE notification_items (
    notification_id uuid NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
    user_id         uuid NOT NULL,
    event_id        uuid NOT NULL,
    node_id         uuid,
    at              timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (notification_id, event_id),
    UNIQUE (user_id, event_id)
);
CREATE INDEX notification_items_recent ON notification_items (notification_id, at DESC);

-- Per-person preferences: which delivery channel (provider) is on for which
-- kind ({"link.upload": {"inapp": true, "email": false}}; absent = the
-- provider's default), each channel's address once one exists, and the time
-- zone and quiet hours later channels and digests need.
CREATE TABLE notification_prefs (
    user_id    uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    tz         text,
    quiet_from time,
    quiet_to   time,
    matrix     jsonb NOT NULL DEFAULT '{}',
    addresses  jsonb NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL DEFAULT now()
);
