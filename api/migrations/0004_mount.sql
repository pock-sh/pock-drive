-- Mount client (pock-drive/1): linked devices and their device-code links.
-- A device's credential is an api_tokens row of kind 'mount'.
ALTER TABLE api_tokens ADD COLUMN kind text NOT NULL DEFAULT 'api' CHECK (kind IN ('api', 'mount'));

CREATE TABLE devices (
    id                uuid PRIMARY KEY,
    user_id           uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_id          uuid NOT NULL REFERENCES api_tokens(id) ON DELETE CASCADE,
    client            text NOT NULL,
    machine           text NOT NULL,
    app_version       text NOT NULL DEFAULT '',
    state             text NOT NULL DEFAULT 'linked',
    mount_path        text NOT NULL DEFAULT '',
    error_code        text NOT NULL DEFAULT '',
    last_heartbeat_at timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    revoked_at        timestamptz
);
CREATE INDEX devices_user ON devices (user_id);
CREATE UNIQUE INDEX devices_token ON devices (token_id);

CREATE TABLE device_links (
    id               uuid PRIMARY KEY,
    device_code_hash bytea NOT NULL UNIQUE,
    user_code        text NOT NULL UNIQUE,
    client           text NOT NULL,
    machine          text NOT NULL,
    app_version      text NOT NULL DEFAULT '',
    ip               text NOT NULL DEFAULT '',
    status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'denied', 'claimed')),
    user_id          uuid REFERENCES users(id) ON DELETE CASCADE,
    read_only        boolean NOT NULL DEFAULT false,
    device_id        uuid REFERENCES devices(id) ON DELETE SET NULL,
    expires_at       timestamptz NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);
