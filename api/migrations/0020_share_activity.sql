-- Share links get an optional readable address (/s/<slug>) next to their
-- random token. Only live links hold a slug: revoking one frees it.
ALTER TABLE share_links ADD COLUMN slug text;
CREATE UNIQUE INDEX share_links_slug ON share_links (lower(slug)) WHERE slug IS NOT NULL AND revoked_at IS NULL;

-- A link's activity (opens, previews, downloads, wrong passwords) is read by
-- link: the sharing activity view and the admin list of links.
CREATE INDEX events_link ON events (link_id, seq DESC) WHERE link_id IS NOT NULL;
