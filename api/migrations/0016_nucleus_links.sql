-- Nucleus links (docs/nucleus-in-drive.md "Nucleus links in drive folders"):
-- a shortcut whose target is a path in the drive's own Nucleus rather than
-- a node. target_uri is the absolute Nucleus path ("/Projects/435 Bourke/usd",
-- no host: the drive is connected to one Nucleus). target_folder is what it
-- was when the link was made: a folder link is browsed in place, a file link
-- previews. A shortcut has target_id or target_uri, never both (target_id
-- also goes NULL when a drive target is deleted forever).
ALTER TABLE nodes ADD COLUMN target_uri text;
ALTER TABLE nodes ADD COLUMN target_folder boolean;
ALTER TABLE nodes ADD CONSTRAINT nodes_target_uri CHECK (
	target_uri IS NULL OR (kind = 'shortcut' AND target_id IS NULL AND target_folder IS NOT NULL AND left(target_uri, 1) = '/'));
ALTER TABLE nodes ADD CONSTRAINT nodes_target_folder CHECK (target_folder IS NULL OR target_uri IS NOT NULL);
-- Moves made through the drive rewrite every link at or under the moved path.
CREATE INDEX nodes_target_uri ON nodes (target_uri text_pattern_ops) WHERE target_uri IS NOT NULL;
