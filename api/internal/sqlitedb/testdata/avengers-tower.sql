-- The fictional Avengers Tower as a project file (OPRJ 1.0), for
-- projectview_test.go. Synthetic data only.
INSERT INTO manifest (row_id, revision, updated_at) VALUES (1, 2, '2026-11-20T09:12:00Z');
INSERT INTO project (row_id, owner_row, id, name, description, grade, declared_building_area_sqm, address_line1, address_locality, address_region, address_postcode, address_country_code, location_building_pin_crs, location_building_pin_latitude, location_building_pin_longitude, location_building_pin_source)
  VALUES (1, 1, 'avengers-tower', 'Avengers Tower', 'A fictional tower.', 'A', 38400, '200 Park Avenue', 'New York', 'NY', '10166', 'US', 'WGS84', 40.7528, -73.9772, 'manual');
INSERT INTO project_tag (owner_row, position, tag) VALUES (1, 1, 'tower'), (1, 0, 'example');
INSERT INTO sources (owner_row, drive_folder_node_id) VALUES (1, '01a1ee06-5500-7000-8000-000000000006');
INSERT INTO overview_model (row_id, owner_row, artifact_storage, artifact_node_id, artifact_version_id, artifact_sha256)
  VALUES (1, 1, 'drive', '01a1ee0b-0e07-7000-8000-000000000001', '01a1ee5d-5074-7000-8000-000000000002', 'abc123');
INSERT INTO floor (owner_row, position, id, name, floor_number, sort_order, elevation_m, net_floor_area_sqm, gross_floor_area_sqm)
  VALUES (1, 0, 'at-ground', 'Ground', 0, 0, 0, 900, 1200), (1, 1, 'at-l41', 'Level 41 Hangar', 41, 41, 150.9, 1000, 1074);
INSERT INTO floor_band (owner_row, position, floor_id, min_y, max_y, approximate) VALUES (1, 0, 'at-l41', 150.9, 154.2, 0);
INSERT INTO space (row_id, owner_row, position, id, name, net_floor_area_sqm) VALUES (1, 1, 0, 'at-lab', 'Research Lab', 700);
INSERT INTO space_member (owner_row, position, floor_id, whole_floor) VALUES (1, 0, 'at-l41', 0);
INSERT INTO asset_reference (row_id, record_key, owner_row, position, role, name, storage, node_id)
  VALUES (1, 'r1', 1, 0, 'floorPlan', 'Level 41 plan', 'drive', '01a1ee0b-0e07-7000-8000-000000000003');
INSERT INTO reference_floor (owner_row, position, floor_id) VALUES (1, 0, 'at-l41');
INSERT INTO project_change (event_type, collection, record_key, occurred_at) VALUES ('created', 'floors', 'at-ground', '2026-11-19T08:00:00Z'), ('updated', 'spaces', 'at-lab', '2026-11-20T09:12:00Z');
