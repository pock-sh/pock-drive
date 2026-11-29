-- Placing 3D models on the map (docs/api.md "Locations and the map"). A
-- hand-set location can also say which way a model faces and how it sits:
--   heading: degrees clockwise from north that the model's forward (-Z in
--            glTF, its "north") turns to. On a folder, a heading makes the
--            location a shared origin that models inside inherit.
--   scale:   multiplies the model's own units (metres) when those are wrong.
--   anchor:  which point of the model is at lat/lon: 'center' (the middle of
--            its base, files' default) or 'origin' (its 0,0,0; folders).
-- alt (already there) is the height above the ground, in metres.
ALTER TABLE node_locations
	ADD COLUMN heading double precision CHECK (heading >= 0 AND heading < 360),
	ADD COLUMN scale   double precision CHECK (scale > 0 AND scale <= 1000),
	ADD COLUMN anchor  text CHECK (anchor IN ('center', 'origin')),
	ADD CONSTRAINT node_locations_placement_manual
		CHECK (source = 'manual' OR (heading IS NULL AND scale IS NULL AND anchor IS NULL));
