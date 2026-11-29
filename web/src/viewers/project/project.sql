-- The project page's data (viewer pock.project, docs/viewers.md): one
-- read-only statement through POST /nodes/{id}/database/query, one JSON value.
-- It reads only tables and columns of the OPRJ schema level 1.0; later 1.x
-- levels add tables and add columns at the end, which this ignores. Every
-- nested value goes through json() so it stays JSON, not a quoted string.
-- api/internal/sqlitedb/projectview_test.go runs this exact file under the
-- drive's SQL sandbox against a synthetic Avengers Tower.
SELECT json_object(
  'manifest', json((SELECT json_object('revision', revision, 'updated_at', updated_at) FROM manifest LIMIT 1)),
  'project', json((SELECT json_object(
      'id', p.id, 'name', p.name, 'description', p.description, 'grade', p.grade,
      'area_sqm', p.declared_building_area_sqm,
      'address', json_array(p.address_line1, p.address_line2, p.address_locality, p.address_region, p.address_postcode, p.address_country_code),
      'pin', json_array(p.location_building_pin_latitude, p.location_building_pin_longitude),
      'tags', json((SELECT json_group_array(t.tag) FROM (SELECT tag FROM project_tag WHERE owner_row = p.row_id ORDER BY position) AS t))
    ) FROM project AS p LIMIT 1)),
  'folder_id', (SELECT drive_folder_node_id FROM sources LIMIT 1),
  'model', json((SELECT json_object(
      'storage', artifact_storage, 'node_id', artifact_node_id, 'version_id', artifact_version_id,
      'uri', artifact_uri, 'sha256', artifact_sha256
    ) FROM overview_model LIMIT 1)),
  'floors', json((SELECT json_group_array(json_object(
      'id', id, 'name', name, 'number', floor_number, 'sort', sort_order, 'position', position,
      'elevation_m', elevation_m, 'nla', net_floor_area_sqm, 'gfa', gross_floor_area_sqm
    )) FROM floor)),
  'bands', json((SELECT json_group_array(json_object('floor_id', floor_id, 'min_y', min_y, 'max_y', max_y)) FROM floor_band)),
  'spaces', json((SELECT json_group_array(json_object(
      'id', s.id, 'name', s.name, 'position', s.position, 'nla', s.net_floor_area_sqm,
      'floors', json((SELECT json_group_array(m.floor_id) FROM space_member AS m WHERE m.owner_row = s.row_id))
    )) FROM space AS s)),
  'deliverables', json((SELECT json_group_array(json_object(
      'id', id, 'name', name, 'kind', kind, 'purpose', purpose, 'state', state, 'position', position, 'space_id', space_id
    )) FROM deliverable)),
  'media', json((SELECT json_group_array(json_object(
      'id', id, 'deliverable_id', deliverable_id, 'role', role, 'created_at', created_at,
      'storage', artifact_storage, 'node_id', artifact_node_id, 'version_id', artifact_version_id
    )) FROM media_version)),
  'reviews', json((SELECT json_group_array(json_object('media_version_id', media_version_id, 'stage', stage, 'decision', decision_id)) FROM review_ref)),
  'references', json((SELECT json_group_array(json_object(
      'key', r.record_key, 'role', r.role, 'name', r.name, 'storage', r.storage, 'position', r.position,
      'node_id', r.node_id, 'version_id', r.version_id, 'uri', r.uri,
      'floors', json((SELECT json_group_array(f.floor_id) FROM reference_floor AS f WHERE f.owner_row = r.row_id)),
      'spaces', json((SELECT json_group_array(x.space_id) FROM reference_space AS x WHERE x.owner_row = r.row_id))
    )) FROM asset_reference AS r)),
  'changes', json((SELECT json_group_array(json_object('revision', revision, 'type', event_type, 'collection', collection, 'at', occurred_at))
    FROM (SELECT revision, event_type, collection, occurred_at FROM project_change ORDER BY revision DESC LIMIT 20)))
) AS page
