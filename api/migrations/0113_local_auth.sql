ALTER TABLE users ADD COLUMN IF NOT EXISTS username text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_hash text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_changed_at timestamptz;
CREATE UNIQUE INDEX IF NOT EXISTS users_username_lower
    ON users (lower(username))
    WHERE username IS NOT NULL AND username <> '';
