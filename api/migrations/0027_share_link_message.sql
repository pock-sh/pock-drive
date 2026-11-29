-- A share link can carry a message for whoever opens it: formatted text,
-- cleaned to a few safe tags when saved, shown at the top of the link's page.
ALTER TABLE share_links ADD COLUMN message text;
