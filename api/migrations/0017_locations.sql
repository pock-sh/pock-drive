-- Where files and folders are (docs/api.md "Locations"). A node has up to two
-- locations: one set by hand ('manual', folders and files) and one the worker
-- read from the current version ('file': photo GPS, a video's location tag,
-- an IFC site). The hand-set one wins wherever a single location is shown.
-- Plain degrees, no PostGIS: the map asks for boxes, and a btree on
-- (lat, lon) answers those at the drive's size.
CREATE TABLE node_locations (
	node_id    uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	source     text NOT NULL CHECK (source IN ('manual', 'file')),
	lat        double precision NOT NULL CHECK (lat BETWEEN -90 AND 90),
	lon        double precision NOT NULL CHECK (lon BETWEEN -180 AND 180),
	alt        double precision,
	label      text CHECK (char_length(label) <= 200),
	-- For 'file': what it was read from (photo | video | ifc).
	read_from  text,
	-- For 'file': the version it was read from.
	version_id uuid REFERENCES versions(id) ON DELETE CASCADE,
	set_by     uuid REFERENCES users(id) ON DELETE SET NULL,
	updated_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (node_id, source),
	CHECK ((source = 'file') = (version_id IS NOT NULL))
);
CREATE INDEX node_locations_point ON node_locations (lat, lon);
