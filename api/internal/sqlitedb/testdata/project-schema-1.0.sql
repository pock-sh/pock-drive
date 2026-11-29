-- Pock project database, draft 1.0.0. Apply once to an empty SQLite database.
-- Enable foreign_keys on every writer connection. Cross-record FKs are deferred
-- so a whole project can be imported in any order within a single transaction.
--
-- Versioning (docs/decisions/0005-schema-versioning.md):
--   PRAGMA application_id = the file family (OPRJ), never changes.
--   PRAGMA user_version   = the schema level, MAJOR*10000 + MINOR*100 (patch is never
--                           encoded). The ONLY authoritative "what shape is this file".
--   format_meta           = key/value facts about the format (versions, provenance),
--                           never referenced, never rebuilt; a new key is an INSERT.
--   format_features       = capabilities readers test for instead of comparing versions.
-- No CHECK pins a version string, and nothing cascades from the manifest row, so a
-- migration never has to rebuild a table just because the version changed, and a
-- mistaken rebuild of manifest fails loudly instead of emptying the project.
-- New columns are added at the END of a table (fresh and migrated files stay identical).
PRAGMA foreign_keys = ON;
BEGIN;
PRAGMA application_id = 0x4F50524A; -- OPRJ
PRAGMA user_version = 10000; -- schema level 1.0

CREATE TABLE format_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

CREATE TABLE format_features (
    name TEXT PRIMARY KEY,
    since TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('active', 'deprecated'))
) STRICT;

-- format_version: the format release whose create or migration last shaped this file.
-- The seed adds created_format_version and created_release; migrations update
-- format_version and last_migration_id; built examples add synthetic = 'true'.
INSERT INTO format_meta (key, value) VALUES ('format_version', '1.0.0');

INSERT INTO format_features (name, since, state) VALUES
    ('manifest.revision', '1.0', 'active'),
    ('change_log', '1.0', 'active'),
    ('drive_records', '1.0', 'active'),
    ('project.address', '1.0', 'active'),
    ('floors', '1.0', 'active'),
    ('spaces', '1.0', 'active'),
    ('references.version_pinned', '1.0', 'active'),
    ('overview_model', '1.0', 'active'),
    ('scopes_options_themes', '1.0', 'active'),
    ('deliverables', '1.0', 'active'),
    ('media_versions', '1.0', 'active'),
    ('review_refs', '1.0', 'active');

CREATE TABLE manifest (
    row_id INTEGER PRIMARY KEY CHECK (row_id = 1),
    json_schema_uri TEXT,
    revision INTEGER NOT NULL CHECK (revision >= 1),
    updated_at TEXT NOT NULL,
    include_floors INTEGER NOT NULL DEFAULT 0 CHECK (include_floors IN (0, 1)),
    include_spaces INTEGER NOT NULL DEFAULT 0 CHECK (include_spaces IN (0, 1)),
    include_references INTEGER NOT NULL DEFAULT 0 CHECK (include_references IN (0, 1)),
    include_scopes INTEGER NOT NULL DEFAULT 0 CHECK (include_scopes IN (0, 1)),
    include_options INTEGER NOT NULL DEFAULT 0 CHECK (include_options IN (0, 1)),
    include_themes INTEGER NOT NULL DEFAULT 0 CHECK (include_themes IN (0, 1)),
    include_still_collections INTEGER NOT NULL DEFAULT 0 CHECK (include_still_collections IN (0, 1)),
    include_deliverables INTEGER NOT NULL DEFAULT 0 CHECK (include_deliverables IN (0, 1)),
    include_media_versions INTEGER NOT NULL DEFAULT 0 CHECK (include_media_versions IN (0, 1)),
    include_review_refs INTEGER NOT NULL DEFAULT 0 CHECK (include_review_refs IN (0, 1))
) STRICT;

CREATE TABLE project (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    name TEXT NOT NULL CHECK (length(name) >= 1),
    include_description INTEGER NOT NULL DEFAULT 0 CHECK (include_description IN (0, 1)),
    description TEXT,
    grade TEXT CHECK (length(grade) >= 1),
    declared_building_area_sqm REAL CHECK (declared_building_area_sqm >= 0),
    website_tenant_id TEXT,
    website_project_id INTEGER CHECK (website_project_id >= 1),
    website_slug TEXT CHECK (length(website_slug) >= 1),
    address_line1 TEXT NOT NULL,
    address_line2 TEXT,
    address_locality TEXT NOT NULL,
    address_region TEXT,
    address_postcode TEXT CHECK (length(address_postcode) >= 1),
    address_country_code TEXT NOT NULL,
    location_building_pin_crs TEXT NOT NULL CHECK (location_building_pin_crs = 'WGS84'),
    location_building_pin_latitude REAL NOT NULL CHECK (location_building_pin_latitude >= -90 AND location_building_pin_latitude <= 90),
    location_building_pin_longitude REAL NOT NULL CHECK (location_building_pin_longitude >= -180 AND location_building_pin_longitude <= 180),
    location_building_pin_source TEXT NOT NULL CHECK (length(location_building_pin_source) >= 1),
    include_tags INTEGER NOT NULL DEFAULT 0 CHECK (include_tags IN (0, 1)),
    UNIQUE (owner_row),
    CHECK ((website_tenant_id IS NULL) = (website_project_id IS NULL)),
    CHECK (website_slug IS NULL OR website_project_id IS NOT NULL)
) STRICT;

CREATE TABLE project_tag (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES project(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    tag TEXT NOT NULL CHECK (length(tag) >= 1),
    UNIQUE (owner_row, position),
    UNIQUE (owner_row, tag)
) STRICT;

CREATE TABLE sources (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    drive_folder_node_id TEXT,
    drive_folder_browse_url TEXT,
    include_twins INTEGER NOT NULL DEFAULT 0 CHECK (include_twins IN (0, 1)),
    UNIQUE (owner_row)
) STRICT;

CREATE TABLE twin (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES sources(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT UNIQUE CHECK (length(id) >= 1),
    website_digital_twin_id INTEGER CHECK (website_digital_twin_id >= 1),
    root_uri TEXT NOT NULL,
    review_stage TEXT CHECK (length(review_stage) >= 1),
    camera_views TEXT CHECK (length(camera_views) >= 1),
    camera_tours TEXT CHECK (length(camera_tours) >= 1),
    design_revision TEXT CHECK (length(design_revision) >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE overview_model (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    artifact_storage TEXT NOT NULL CHECK (artifact_storage IN ('drive', 's3', 'https')),
    artifact_node_id TEXT,
    artifact_version_id TEXT,
    artifact_uri TEXT,
    artifact_checkpoint TEXT CHECK (length(artifact_checkpoint) >= 1),
    artifact_sha256 TEXT,
    placement_anchor_crs TEXT CHECK (placement_anchor_crs = 'WGS84'),
    placement_anchor_latitude REAL CHECK (placement_anchor_latitude >= -90 AND placement_anchor_latitude <= 90),
    placement_anchor_longitude REAL CHECK (placement_anchor_longitude >= -180 AND placement_anchor_longitude <= 180),
    placement_anchor_source TEXT CHECK (length(placement_anchor_source) >= 1),
    placement_rotation_degrees REAL CHECK (placement_rotation_degrees >= -360 AND placement_rotation_degrees <= 360),
    placement_altitude_m REAL,
    placement_vertical_datum TEXT CHECK (length(placement_vertical_datum) >= 1),
    include_floor_bands INTEGER NOT NULL DEFAULT 0 CHECK (include_floor_bands IN (0, 1)),
    include_space_bindings INTEGER NOT NULL DEFAULT 0 CHECK (include_space_bindings IN (0, 1)),
    include_twin_registrations INTEGER NOT NULL DEFAULT 0 CHECK (include_twin_registrations IN (0, 1)),
    include_tour_paths INTEGER NOT NULL DEFAULT 0 CHECK (include_tour_paths IN (0, 1)),
    UNIQUE (owner_row),
    CHECK ((placement_altitude_m IS NULL) = (placement_vertical_datum IS NULL)),
    CHECK ((placement_rotation_degrees IS NULL) = (placement_anchor_crs IS NULL)
       AND (placement_rotation_degrees IS NULL) = (placement_anchor_latitude IS NULL)
       AND (placement_rotation_degrees IS NULL) = (placement_anchor_longitude IS NULL)
       AND (placement_rotation_degrees IS NULL) = (placement_anchor_source IS NULL)),
    CHECK (placement_altitude_m IS NULL OR placement_rotation_degrees IS NOT NULL),
    CHECK (CASE artifact_storage
        WHEN 'drive' THEN artifact_node_id IS NOT NULL AND artifact_uri IS NULL AND artifact_checkpoint IS NULL AND artifact_version_id IS NOT NULL
        WHEN 's3' THEN artifact_node_id IS NULL AND artifact_uri GLOB 's3://*/*' AND artifact_checkpoint IS NULL
        WHEN 'https' THEN artifact_node_id IS NULL AND artifact_uri GLOB 'https://*' AND artifact_version_id IS NULL AND artifact_checkpoint IS NULL
    END IS TRUE)
) STRICT;

CREATE TABLE floor_band (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES overview_model(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    floor_id TEXT NOT NULL REFERENCES floor(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(floor_id) >= 1),
    min_y REAL NOT NULL,
    max_y REAL NOT NULL,
    approximate INTEGER NOT NULL CHECK (approximate IN (0, 1)),
    UNIQUE (owner_row, position),
    CHECK (min_y < max_y)
) STRICT;

CREATE TABLE space_binding (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES overview_model(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    space_id TEXT NOT NULL REFERENCES space(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(space_id) >= 1),
    bounds_min_x REAL,
    bounds_min_y REAL,
    bounds_min_z REAL,
    bounds_max_x REAL,
    bounds_max_y REAL,
    bounds_max_z REAL,
    include_node_indices INTEGER NOT NULL DEFAULT 0 CHECK (include_node_indices IN (0, 1)),
    UNIQUE (owner_row, position),
    CHECK ((bounds_min_y IS NULL) = (bounds_min_x IS NULL) AND (bounds_min_z IS NULL) = (bounds_min_x IS NULL)),
    CHECK ((bounds_max_y IS NULL) = (bounds_max_x IS NULL) AND (bounds_max_z IS NULL) = (bounds_max_x IS NULL)),
    CHECK ((bounds_min_x IS NULL) = (bounds_max_x IS NULL) AND bounds_min_x <= bounds_max_x AND bounds_min_y <= bounds_max_y AND bounds_min_z <= bounds_max_z)
) STRICT;

CREATE TABLE binding_node (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES space_binding(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    node_index INTEGER NOT NULL CHECK (node_index >= 0),
    UNIQUE (owner_row, position),
    UNIQUE (owner_row, node_index)
) STRICT;

CREATE TABLE twin_registration (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES overview_model(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    twin_id TEXT NOT NULL REFERENCES twin(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(twin_id) >= 1),
    design_revision TEXT NOT NULL CHECK (length(design_revision) >= 1),
    source TEXT NOT NULL CHECK (length(source) >= 1),
    m00 REAL NOT NULL,
    m10 REAL NOT NULL,
    m20 REAL NOT NULL,
    m30 REAL NOT NULL,
    m01 REAL NOT NULL,
    m11 REAL NOT NULL,
    m21 REAL NOT NULL,
    m31 REAL NOT NULL,
    m02 REAL NOT NULL,
    m12 REAL NOT NULL,
    m22 REAL NOT NULL,
    m32 REAL NOT NULL,
    m03 REAL NOT NULL,
    m13 REAL NOT NULL,
    m23 REAL NOT NULL,
    m33 REAL NOT NULL,
    UNIQUE (owner_row, position),
    CHECK (m30 = 0 AND m31 = 0 AND m32 = 0 AND m33 = 1)
) STRICT;

CREATE TABLE tour_path (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES overview_model(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    twin_id TEXT NOT NULL REFERENCES twin(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(twin_id) >= 1),
    route_prim TEXT NOT NULL CHECK (length(route_prim) >= 1),
    design_revision TEXT NOT NULL CHECK (length(design_revision) >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE tour_point (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES tour_path(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    point_x REAL NOT NULL,
    point_y REAL NOT NULL,
    point_z REAL NOT NULL,
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE floor (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    name TEXT NOT NULL CHECK (length(name) >= 1),
    floor_number INTEGER,
    sort_order INTEGER,
    elevation_m REAL,
    net_floor_area_sqm REAL CHECK (net_floor_area_sqm >= 0),
    gross_floor_area_sqm REAL CHECK (gross_floor_area_sqm >= 0),
    website_floor_id INTEGER CHECK (website_floor_id >= 1),
    website_level_id INTEGER CHECK (website_level_id >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE space (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    name TEXT NOT NULL CHECK (length(name) >= 1),
    net_floor_area_sqm REAL CHECK (net_floor_area_sqm >= 0),
    website_space_id INTEGER CHECK (website_space_id >= 1),
    website_suite_id INTEGER CHECK (website_suite_id >= 1),
    website_level_id INTEGER CHECK (website_level_id >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE space_member (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES space(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    floor_id TEXT NOT NULL REFERENCES floor(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(floor_id) >= 1),
    whole_floor INTEGER NOT NULL CHECK (whole_floor IN (0, 1)),
    area_sqm REAL CHECK (area_sqm >= 0),
    part_space_id TEXT REFERENCES space(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(part_space_id) >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE asset_reference (
    row_id INTEGER PRIMARY KEY,
    record_key TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(16)))),
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    role TEXT NOT NULL CHECK (length(role) >= 1),
    name TEXT NOT NULL CHECK (length(name) >= 1),
    storage TEXT NOT NULL CHECK (storage IN ('drive', 's3', 'https')),
    node_id TEXT,
    version_id TEXT,
    uri TEXT,
    checkpoint TEXT CHECK (length(checkpoint) >= 1),
    sha256 TEXT,
    include_floor_ids INTEGER NOT NULL DEFAULT 0 CHECK (include_floor_ids IN (0, 1)),
    include_space_ids INTEGER NOT NULL DEFAULT 0 CHECK (include_space_ids IN (0, 1)),
    UNIQUE (owner_row, position),
    CHECK (CASE storage
        WHEN 'drive' THEN node_id IS NOT NULL AND uri IS NULL AND checkpoint IS NULL
        WHEN 's3' THEN node_id IS NULL AND uri GLOB 's3://*/*' AND checkpoint IS NULL
        WHEN 'https' THEN node_id IS NULL AND uri GLOB 'https://*' AND version_id IS NULL AND checkpoint IS NULL
    END IS TRUE)
) STRICT;

CREATE TABLE reference_floor (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES asset_reference(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    floor_id TEXT NOT NULL REFERENCES floor(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(floor_id) >= 1),
    UNIQUE (owner_row, position),
    UNIQUE (owner_row, floor_id)
) STRICT;

CREATE TABLE reference_space (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES asset_reference(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    space_id TEXT NOT NULL REFERENCES space(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(space_id) >= 1),
    UNIQUE (owner_row, position),
    UNIQUE (owner_row, space_id)
) STRICT;

CREATE TABLE scope (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    name TEXT NOT NULL CHECK (length(name) >= 1),
    variant TEXT CHECK (length(variant) >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE scope_floor (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES scope(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    floor_id TEXT NOT NULL REFERENCES floor(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(floor_id) >= 1),
    UNIQUE (owner_row, position),
    UNIQUE (owner_row, floor_id)
) STRICT;

CREATE TABLE design_option (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    scope_id TEXT NOT NULL REFERENCES scope(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(scope_id) >= 1),
    name TEXT NOT NULL,
    variant TEXT CHECK (length(variant) >= 1),
    binding TEXT NOT NULL CHECK (binding IN ('authoredIds', 'validatedNames', 'unresolved')),
    include_suite_ids INTEGER NOT NULL DEFAULT 0 CHECK (include_suite_ids IN (0, 1)),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE option_space (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES design_option(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    space_id TEXT NOT NULL REFERENCES space(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(space_id) >= 1),
    UNIQUE (owner_row, position),
    UNIQUE (owner_row, space_id)
) STRICT;

CREATE TABLE option_theme (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES design_option(row_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    theme_id TEXT NOT NULL REFERENCES theme(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(theme_id) >= 1),
    UNIQUE (owner_row, position),
    UNIQUE (owner_row, theme_id)
) STRICT;

CREATE TABLE theme (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    name TEXT NOT NULL CHECK (length(name) >= 1),
    variant TEXT NOT NULL CHECK (length(variant) >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE still_collection (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    twin_id TEXT NOT NULL REFERENCES twin(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(twin_id) >= 1),
    scope_id TEXT REFERENCES scope(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(scope_id) >= 1),
    option_id TEXT REFERENCES design_option(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(option_id) >= 1),
    collection_prim TEXT NOT NULL CHECK (length(collection_prim) >= 1),
    required INTEGER CHECK (required IN (0, 1)),
    UNIQUE (owner_row, position)
) STRICT;

CREATE TABLE deliverable (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    kind TEXT NOT NULL CHECK (kind IN ('still', 'tour')),
    purpose TEXT NOT NULL CHECK (purpose IN ('look', 'modelReview')),
    state TEXT NOT NULL CHECK (state IN ('pendingCamera', 'needsBinding', 'needsPreflight', 'ready', 'retired')),
    name TEXT NOT NULL CHECK (length(name) >= 1),
    twin_id TEXT NOT NULL REFERENCES twin(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(twin_id) >= 1),
    scope_id TEXT REFERENCES scope(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(scope_id) >= 1),
    option_id TEXT REFERENCES design_option(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(option_id) >= 1),
    theme_id TEXT REFERENCES theme(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(theme_id) >= 1),
    space_id TEXT REFERENCES space(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(space_id) >= 1),
    suite_assignment TEXT CHECK (suite_assignment IN ('assigned', 'wholeScope', 'unassigned')),
    design_revision TEXT NOT NULL CHECK (length(design_revision) >= 1),
    UNIQUE (owner_row, position),
    CHECK (kind <> 'still' OR purpose = 'look'),
    CHECK (purpose <> 'modelReview' OR theme_id IS NULL),
    CHECK ((suite_assignment IS 'assigned') = (space_id IS NOT NULL)),
    CHECK (state <> 'ready' OR (scope_id IS NOT NULL AND option_id IS NOT NULL
           AND (purpose <> 'look' OR theme_id IS NOT NULL)))
) STRICT;

CREATE TABLE still_camera (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES deliverable(row_id) ON DELETE CASCADE,
    collection_id TEXT REFERENCES still_collection(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(collection_id) >= 1),
    sequence_camera_prim TEXT CHECK (length(sequence_camera_prim) >= 1),
    source_camera_prim TEXT CHECK (length(source_camera_prim) >= 1),
    frame INTEGER,
    output_name TEXT CHECK (length(output_name) >= 1),
    UNIQUE (owner_row)
) STRICT;

CREATE TABLE tour_camera (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES deliverable(row_id) ON DELETE CASCADE,
    route_prim TEXT NOT NULL CHECK (length(route_prim) >= 1),
    recorded_camera_prim TEXT CHECK (length(recorded_camera_prim) >= 1),
    start_frame INTEGER,
    end_frame INTEGER,
    fps REAL,
    UNIQUE (owner_row)
) STRICT;

CREATE TABLE media_version (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    id TEXT NOT NULL UNIQUE CHECK (length(id) >= 1),
    deliverable_id TEXT NOT NULL REFERENCES deliverable(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(deliverable_id) >= 1),
    design_revision TEXT NOT NULL CHECK (length(design_revision) >= 1),
    created_at TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('still', 'frameSet', 'playableVideo', 'preview', 'poster')),
    derived_from_media_version_id TEXT REFERENCES media_version(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(derived_from_media_version_id) >= 1),
    producer_environment TEXT NOT NULL CHECK (length(producer_environment) >= 1),
    producer_system TEXT NOT NULL CHECK (length(producer_system) >= 1),
    producer_job_id TEXT NOT NULL CHECK (length(producer_job_id) >= 1),
    producer_output_id TEXT NOT NULL CHECK (length(producer_output_id) >= 1),
    artifact_storage TEXT NOT NULL CHECK (artifact_storage IN ('drive', 's3', 'https')),
    artifact_node_id TEXT,
    artifact_version_id TEXT,
    artifact_uri TEXT,
    artifact_checkpoint TEXT CHECK (length(artifact_checkpoint) >= 1),
    artifact_sha256 TEXT,
    UNIQUE (owner_row, position),
    CHECK (CASE artifact_storage
        WHEN 'drive' THEN artifact_node_id IS NOT NULL AND artifact_uri IS NULL AND artifact_checkpoint IS NULL AND artifact_version_id IS NOT NULL
        WHEN 's3' THEN artifact_node_id IS NULL AND artifact_uri GLOB 's3://*/*' AND artifact_checkpoint IS NULL
        WHEN 'https' THEN artifact_node_id IS NULL AND artifact_uri GLOB 'https://*' AND artifact_version_id IS NULL AND artifact_checkpoint IS NULL
    END IS TRUE),
    UNIQUE (producer_environment, producer_system, producer_job_id, producer_output_id, role)
) STRICT;

CREATE TABLE review_ref (
    row_id INTEGER PRIMARY KEY,
    owner_row INTEGER NOT NULL REFERENCES manifest(row_id),
    position INTEGER NOT NULL CHECK (position >= 0),
    round_id TEXT NOT NULL CHECK (length(round_id) >= 1),
    stage TEXT NOT NULL CHECK (stage IN ('modelReview', 'firstLook', 'finalLook')),
    media_version_id TEXT NOT NULL REFERENCES media_version(id) DEFERRABLE INITIALLY DEFERRED CHECK (length(media_version_id) >= 1),
    decision_id TEXT CHECK (length(decision_id) >= 1),
    publication_receipt_id TEXT CHECK (length(publication_receipt_id) >= 1),
    UNIQUE (owner_row, position)
) STRICT;

CREATE INDEX floor_band_floor_id ON floor_band (floor_id);
CREATE INDEX space_binding_space_id ON space_binding (space_id);
CREATE INDEX twin_registration_twin_id ON twin_registration (twin_id);
CREATE INDEX tour_path_twin_id ON tour_path (twin_id);
CREATE INDEX space_member_floor_id ON space_member (floor_id);
CREATE INDEX space_member_part_space_id ON space_member (part_space_id);
CREATE INDEX reference_floor_floor_id ON reference_floor (floor_id);
CREATE INDEX reference_space_space_id ON reference_space (space_id);
CREATE INDEX scope_floor_floor_id ON scope_floor (floor_id);
CREATE INDEX design_option_scope_id ON design_option (scope_id);
CREATE INDEX option_space_space_id ON option_space (space_id);
CREATE INDEX option_theme_theme_id ON option_theme (theme_id);
CREATE INDEX still_collection_twin_id ON still_collection (twin_id);
CREATE INDEX still_collection_scope_id ON still_collection (scope_id);
CREATE INDEX still_collection_option_id ON still_collection (option_id);
CREATE INDEX deliverable_twin_id ON deliverable (twin_id);
CREATE INDEX deliverable_scope_id ON deliverable (scope_id);
CREATE INDEX deliverable_option_id ON deliverable (option_id);
CREATE INDEX deliverable_theme_id ON deliverable (theme_id);
CREATE INDEX deliverable_space_id ON deliverable (space_id);
CREATE INDEX still_camera_collection_id ON still_camera (collection_id);
CREATE INDEX media_version_deliverable_id ON media_version (deliverable_id);
CREATE INDEX media_version_derived_from_media_version_id ON media_version (derived_from_media_version_id);
CREATE INDEX review_ref_media_version_id ON review_ref (media_version_id);

-- One durable event per committed project edit. A relay can replay revisions.
CREATE TABLE project_change (
    revision INTEGER PRIMARY KEY CHECK (revision >= 1),
    event_type TEXT NOT NULL,
    collection TEXT NOT NULL,
    record_key TEXT NOT NULL,
    occurred_at TEXT NOT NULL
) STRICT;

-- The project's searchable records. Keys are stable within their collection.
CREATE VIEW drive_records (collection, record_key, label, summary) AS
    SELECT 'projects', id, name, address_line1 || ', ' || address_locality FROM project
    UNION ALL SELECT 'floors', id, name, 'Floor' FROM floor
    UNION ALL SELECT 'spaces', id, name, 'Space' FROM space
    UNION ALL SELECT 'references', record_key, name, role || ' / ' || storage FROM asset_reference
    UNION ALL SELECT 'deliverables', id, name, kind || ' / ' || state FROM deliverable
    UNION ALL SELECT 'media', id, role, producer_system || ' / ' || producer_job_id FROM media_version;

COMMIT;
