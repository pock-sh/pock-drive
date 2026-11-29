-- Vault folders and passkeys on PostgreSQL. Until now only SQLite and libSQL
-- drives created these tables (at runtime), so on PostgreSQL every vault and
-- passkey route failed. Same columns as sqlite/schema.sql; times are Unix
-- seconds there and here.
CREATE TABLE IF NOT EXISTS vault_folders (
    folder_id        uuid PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    salt_b64         text NOT NULL,
    verify_token_b64 text NOT NULL,
    kdf              text NOT NULL DEFAULT 'argon2id',
    cipher           text NOT NULL DEFAULT 'xchacha20poly1305',
    created_by       text NOT NULL DEFAULT '',
    created_at       bigint NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS webauthn_credentials (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    label           text NOT NULL,
    cred_id_b64     text NOT NULL UNIQUE,
    pubkey_alg      integer NOT NULL,
    pubkey_spki_b64 text NOT NULL,
    sign_count      bigint NOT NULL DEFAULT 0,
    created_at      bigint NOT NULL DEFAULT 0,
    last_used_at    bigint NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS webauthn_credentials_user ON webauthn_credentials (user_id);

-- Single-use ceremony challenges; user_id is '' for a sign-in challenge.
CREATE TABLE IF NOT EXISTS webauthn_challenges (
    challenge  text PRIMARY KEY,
    user_id    text NOT NULL DEFAULT '',
    kind       text NOT NULL,
    rp_id      text NOT NULL,
    expires_at bigint NOT NULL
);
CREATE INDEX IF NOT EXISTS webauthn_challenges_expiry ON webauthn_challenges (expires_at);

-- A sign-in (password, passkey) hands clients that can't hold the session
-- cookie a bearer token of kind 'session', which expires with the session.
-- 'federated' is the token a trusted peer drive's assertion is exchanged for.
ALTER TABLE api_tokens DROP CONSTRAINT IF EXISTS api_tokens_kind_check;
ALTER TABLE api_tokens ADD CONSTRAINT api_tokens_kind_check CHECK (kind IN ('api', 'mount', 'session', 'federated'));
