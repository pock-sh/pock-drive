-- Desktop client releases (core/clientreleases.go) and the platform a
-- linked device runs on. Additive: new tables, and two columns with a
-- constant default (no table rewrite).
--
-- A release is a signed manifest kept byte for byte as published (the
-- signature covers those exact bytes) with the public key id that verified
-- it; the drive holds public keys only. Its artifacts are objects under
-- client-releases/<version>/<file>, hashed by the drive at publish. A
-- channel points at one release; re-pointing it keeps the history.
SET LOCAL lock_timeout = '5s';

CREATE TABLE client_releases (
    id           uuid PRIMARY KEY,
    channel      text NOT NULL,
    version      text NOT NULL,
    manifest     bytea NOT NULL,
    key_id       text NOT NULL,
    signature    bytea NOT NULL,
    published_at timestamptz NOT NULL,
    rollback     boolean NOT NULL DEFAULT false,
    created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX client_releases_channel ON client_releases (channel, created_at DESC);

CREATE TABLE client_release_artifacts (
    release_id uuid NOT NULL REFERENCES client_releases(id) ON DELETE CASCADE,
    platform   text NOT NULL,
    role       text NOT NULL,
    version    text NOT NULL,
    file       text NOT NULL,
    object_key text NOT NULL,
    size       bigint NOT NULL,
    sha256     text NOT NULL,
    PRIMARY KEY (release_id, platform, role)
);
CREATE INDEX client_release_artifacts_file ON client_release_artifacts (version, file);

CREATE TABLE client_release_channels (
    channel    text PRIMARY KEY,
    release_id uuid NOT NULL REFERENCES client_releases(id),
    updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE devices ADD COLUMN platform text NOT NULL DEFAULT '';
ALTER TABLE device_links ADD COLUMN platform text NOT NULL DEFAULT '';
