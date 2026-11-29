-- Optional custom subdomain/hostname, per-share ThemeConfig JSON, and host-mount
-- subfolder path for public share links.
ALTER TABLE share_links ADD COLUMN custom_host text;
ALTER TABLE share_links ADD COLUMN theme_json text;
ALTER TABLE share_links ADD COLUMN host_rel text;
