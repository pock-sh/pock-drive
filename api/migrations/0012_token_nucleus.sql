-- A personal token can reach the person's Nucleus through the WebDAV mount
-- (docs/nucleus-in-drive.md "In the Finder mount"), only when they turned
-- it on for that token. Off for every existing token.
ALTER TABLE api_tokens ADD COLUMN nucleus boolean NOT NULL DEFAULT false;
