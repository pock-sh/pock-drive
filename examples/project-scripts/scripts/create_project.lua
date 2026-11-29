-- Create project: the wizard behind the "Create project" button.
--
-- What it does: asks for the project's name, its address (searched and pinned
-- on a map) and what kind of project it is, shows what it is about to make,
-- and on Confirm makes the project folder with the standard folders of
-- template/template.json and its manifest, project.sqlite: the database is
-- created from schema/create.sql with the operations of
-- operations/registry.json, then seeded through seed_project with the
-- wizard's answers. A tower also gets its floors (set_floors). It tags
-- nothing, announces script.project.created on the new folder and opens it
-- for the person who ran it.
--
-- Bound to: the Projects folder. The button shows on Projects itself, in the
-- New menu and the toolbar.
--
-- Who may run it: drive admins, and the members of the group named
-- PROJECT_CREATORS below ("Project creators"). The drive finds the group by
-- its name when someone clicks; on a drive with no such group the button is
-- left to admins until one is made (no new version needed), and the
-- approval screen says whether the name finds a group.
--
-- Rights (what an admin approves, and why):
--   drive.read                              binding                   check names and find what it made
--   drive.create                            binding                   make the project folder and its standard folders
--   db.create                               binding:*/project.sqlite  create the manifest, and nothing else
--   db.run [seed_project, set_floors]       binding:*/project.sqlite  write the manifest's first rows, only these two ways
--   events.emit [created]                   binding:*                 announce the new project on its folder
--   drive.write_beyond_caller               binding                   the group's members may not add to Projects themselves:
--                                                                     this lets the wizard make the project folder for them
--   db.read                                 binding:*/project.sqlite  on a resumed request, check whether the manifest has its first rows
--   store                                   binding                   remember each request and its steps, to resume one that stopped
--
-- seed_project and set_floors are managers' operations: the drive lets the
-- script run them because db.run names them (the approval screen says so),
-- not because the script stands as a manager anywhere.
--
-- Because of drive.write_beyond_caller the drive shows the person only
-- whether the run finished (admins see the rest), and the one declared
-- refusal below (a name already taken); run.reveal sends them to the new
-- folder.
--
-- Who manages the new project: it inherits Projects' sharing, nothing
-- more. The person who created it gets no role of their own on it; they
-- see it as they see Projects. An admin (or a manager of Projects) sets who
-- manages it, in the drive's sharing, as for any folder. The script grants
-- nothing.
--
-- The address must have its state or region and its postcode (the
-- manifest refuses an address without them): the form says so at the
-- address step (required_parts), before anything is made.

-- The group whose members may create projects, besides admins: its name
-- (any case) or its id.
local PROJECT_CREATORS = "Project creators"

local FORMAT -- the format's folders, schema and operations: generated at the end of this file

-- A job code made from the name when none is given: "Avengers Tower" -> "AVENGERS-TOWER".
local function code_from(name)
  local code = name:upper():gsub("[^A-Z0-9]+", "-"):gsub("^-+", ""):gsub("-+$", "")
  return code:sub(1, 20)
end

-- The floors of a tower: basements, the ground floor, then the levels above,
-- named as the format's example names them (f-b1 "Basement 1", f-g "Ground",
-- f-01 "Level 1").
local function tower_floors(storeys, basements)
  local floors = {}
  for b = basements, 1, -1 do
    floors[#floors + 1] = { floor_id = "f-b" .. b, floor_name = "Basement " .. b, floor_number = -b }
  end
  floors[#floors + 1] = { floor_id = "f-g", floor_name = "Ground", floor_number = 0 }
  for n = 1, storeys - 1 do
    floors[#floors + 1] = { floor_id = string.format("f-%02d", n), floor_name = "Level " .. n, floor_number = n }
  end
  return floors
end

-- Making a project is several writes (the folder, its folders, the manifest,
-- its first rows, the announcement), not one transaction: a run can stop
-- part way (a worker lost, the drive restarted). So each request is
-- remembered in the binding's store under the project's name before
-- anything is made, with each step as it is done. Running the wizard again
-- with the same name picks up where that run stopped, but only in the folder
-- the record names, made by this script: a folder of that name it did not
-- make is never adopted (the person is told the name is taken).
local function request_key(name)
  -- A store key is letters, digits and _ . : / - (at most 100): two names
  -- that differ only elsewhere share a key, and then the later one's record
  -- wins; the folder check below still never adopts the other's folder.
  local k = name:lower():gsub("[^a-z0-9_.-]", "_")
  return "p/" .. k:sub(1, 98)
end

local function create_project(ctx, input)
  local site, name = input.site, input.name
  -- seed_project takes every part of the address; the form's address field
  -- requires the region and postcode (required_parts), so they are here.
  local key = request_key(name)
  local rec = drive.store.get(key)
  local function save()
    drive.store.set(key, rec)
  end

  -- 1. The project folder, named after the project, in Projects.
  local ok, project = pcall(drive.folders.create, ctx.folder.id, name)
  if ok then
    rec = { folder = project.id, steps = {} }
    save()
  else
    if type(project) ~= "table" or project.code ~= "conflict" then
      error(project, 0)
    end
    -- Taken: ours to finish only if our record names that very folder.
    local there = drive.nodes.find(ctx.folder.id, name)
    if rec == nil or rec.folder == nil or there == nil or there.id ~= rec.folder then
      run.refuse("name_taken")
    end
    project = there
  end
  local steps = rec.steps

  -- 2. The standard folders, from the template (parents come first);
  -- ensure, inside our own folder, so a resumed run makes only what's missing.
  local made = { [""] = project.id }
  for _, folder in ipairs(FORMAT.create) do
    local parent = made[table.concat(folder.path, "/", 1, #folder.path - 1)]
    made[table.concat(folder.path, "/")] = drive.folders.ensure(parent, folder.path[#folder.path]).id
  end

  -- 3. The manifest: the format's schema with its registered operations,
  -- in one step, then its first rows.
  local manifest, manifest_made
  if steps.manifest then
    manifest = { id = steps.manifest }
  else
    if drive.nodes.find(project.id, FORMAT.manifest) ~= nil then
      -- Made by someone else, or by a run that stopped before noting it:
      -- not ours to trust. An admin looks.
      error({ code = "conflict", message = FORMAT.manifest .. " is already in the new project, and this wizard has no record of making it; an admin can check it and remove it" }, 0)
    end
    manifest = drive.db.create(project.id, FORMAT.manifest, {
      schema_sql = FORMAT.schema_sql,
      statements = FORMAT.registry.statements,
      operations = FORMAT.registry.operations,
    })
    steps.manifest, manifest_made = manifest.id, true
    save()
  end
  local at, code = time.now(), input.code
  if code == nil or code == "" then
    code = code_from(name)
  end
  -- A run that stopped after seeding but before noting it: the project row
  -- is there. Checked, then acted on (the manifest is this run's own).
  local function seeded()
    if steps.seeded then
      return true
    end
    if not steps.manifest or tostring(manifest.id):sub(1, 5) == "plan:" then
      return false
    end
    local r = drive.db.query(manifest.id, "SELECT count(*) AS n FROM project", {}).rows[1]
    return r ~= nil and ((r.n or r[1]) or 0) > 0
  end
  -- In a preview the manifest is only planned: the drive checks these calls
  -- against the operations it is about to install, and lists them.
  if not seeded() then
    drive.db.run(manifest.id, FORMAT.seed_operation, {
      at = at,
      project_id = code,
      project_name = name,
      line1 = site.line1,
      locality = site.locality,
      region = site.region,
      postcode = site.postcode,
      country = site.country,
      lat = site.lat,
      lon = site.lon,
      pin_source = site.pin_source,
      drive_folder_node_id = project.id,
      created_release = "pock-projects " .. FORMAT.version,
    })
  end
  steps.seeded = true
  save()
  local floors = {}
  if input.kind == "tower" then
    floors = tower_floors(input.storeys, input.basements or 0)
    if not steps.floors then
      -- set_floors adds or updates each floor by its id: running it again
      -- changes nothing but the manifest's revision.
      drive.db.run(manifest.id, "set_floors", { floors = floors, at = at })
      steps.floors = true
      save()
    end
  end

  drive.events.emit("created", project.id, { name = name, code = code, kind = input.kind, floors = #floors })
  -- Done: the record goes (a binding remembers at most 128 keys). A run that
  -- stops between the announcement and this announces again when resumed.
  drive.store.delete(key)
  -- A run reveals only what it made itself: a resumed request shows the
  -- person the manifest it made inside their project, or nothing.
  if ok then
    run.reveal(project.id)
  elseif manifest_made then
    run.reveal(manifest.id)
  end
  return { project = project.id, manifest = manifest.id, code = code, floors = #floors }
end

local script = drive.script {
  api = 1,
  title = "Create project",
  description = "A wizard that makes a project folder from the pock-projects template, with its manifest.",
  owner = "pock-projects",
  rights = {
    { "drive.read", "binding" },
    { "drive.create", "binding" },
    { "db.create", "binding:*/project.sqlite" },
    { "db.run", "binding:*/project.sqlite", { "seed_project", "set_floors" } },
    { "events.emit", "binding:*", { "created" } },
    { "drive.write_beyond_caller", "binding" },
    { "db.read", "binding:*/project.sqlite" },
    { "store", "binding" },
  },
  events = {
    namespace = "project",
    emits = { created = { about = "A project was created from the template" } },
  },
  actions = {
    create_project = {
      label = "Create project",
      icon = "folder-plus",
      placement = { "new_menu", "toolbar" },
      where = "anchor",
      who = { run = { admins = true, groups = { PROJECT_CREATORS } } },
      -- Told to the person even though the run's result is withheld: the
      -- words are fixed here and shown at approval.
      refusals = {
        name_taken = { field = "name", message = "There is already a project with this name. Choose another name." },
      },
      steps = {
        { title = "The project", fields = {
          { name = "name", type = "text", label = "Project name", required = true, max_length = 80,
            pattern = "[^/\\\\]+", placeholder = "Avengers Tower", help = "The project's folder gets this name." },
          { name = "code", type = "text", label = "Job code (optional)", max_length = 20,
            pattern = "[A-Za-z0-9][A-Za-z0-9-]*", help = "Left empty, one is made from the name." },
        } },
        { title = "Where it is", fields = {
          { name = "site", type = "address", label = "Address", required = true, required_parts = { "region", "postcode" },
            help = "Search for the address, then drag the pin onto the building." },
        } },
        { title = "What it is", fields = {
          { name = "kind", type = "select", label = "Kind of project", default = "tower", options = {
            { value = "tower", label = "A building: set up its floors" },
            { value = "precinct", label = "Several buildings on one site" },
            { value = "interior", label = "An interior: one floor or suite" },
          } },
        } },
        { title = "The building", when = { field = "kind", is = "tower" }, fields = {
          { name = "storeys", type = "number", label = "Storeys above ground, the ground floor included",
            required = true, integer = true, min = 1, max = 200 },
          { name = "basements", type = "number", label = "Basement levels", integer = true, min = 0, max = 20, default = 0 },
        } },
      },
      run = create_project,
    },
  },
}

-- BEGIN GENERATED by tools/opj scripts (folders, manifest): do not edit by hand
FORMAT = {
  version = "1.0.0-dev",
  schema_level = 10000,
  -- Folder names by template key (template/template.json). Address folders by key:
  -- a rename in the template is then one regenerated line here.
  folders = {
    inbox = "Inbox",
    reference = "Reference",
    models = "Models",
    working = "Working",
    deliverables = "Deliverables",
    ["deliverables.hero"] = "Hero",
    ["deliverables.superseded"] = "Superseded",
    admin = "Admin",
  },
  -- The folders a new project gets (create = "always"), parents first.
  create = {
    { key = "inbox", path = { "Inbox" } },
    { key = "reference", path = { "Reference" } },
    { key = "models", path = { "Models" } },
    { key = "working", path = { "Working" } },
    { key = "deliverables", path = { "Deliverables" } },
    { key = "deliverables.hero", path = { "Deliverables", "Hero" } },
  },
  manifest = "project.sqlite",
  -- The kinds of document the Inbox suggests (the inbox entry's suggested_tags).
  doc_kinds = {
    "doc.kind:drawing",
    "doc.kind:document",
    "doc.kind:brand",
    "doc.kind:photo",
    "doc.kind:source-model",
  },
  seed_operation = "seed_project",
  -- operations/registry.json, as drive.db.create takes it.
  registry = {
    statements = {
      {
        name = "seed_manifest",
        internal = true,
        description = "The single manifest row, at revision 1.",
        sql = "INSERT INTO manifest (row_id, revision, updated_at, include_floors, include_spaces, include_references, include_deliverables, include_media_versions) VALUES (1, 1, :at, 1, 1, 1, 1, 1)",
      },
      {
        name = "seed_format_meta",
        internal = true,
        description = "Record which format version and release created the project. The version is read from the file (create.sql wrote it), never taken from the caller.",
        sql = "INSERT INTO format_meta (key, value) SELECT 'created_format_version', value FROM format_meta WHERE key = 'format_version' UNION ALL SELECT 'created_release', :created_release",
      },
      {
        name = "insert_project",
        internal = true,
        description = "The project row: identity, street address and WGS84 building pin.",
        sql = "INSERT INTO project (owner_row, id, name, address_line1, address_locality, address_region, address_postcode, address_country_code, location_building_pin_crs, location_building_pin_latitude, location_building_pin_longitude, location_building_pin_source) VALUES (1, :project_id, :project_name, :line1, :locality, :region, :postcode, :country, 'WGS84', :lat, :lon, :pin_source)",
      },
      {
        name = "seed_sources",
        internal = true,
        description = "Where the project lives on the drive (its root folder node).",
        sql = "INSERT INTO sources (owner_row, drive_folder_node_id, include_twins) VALUES (1, :drive_folder_node_id, 1)",
      },
      {
        name = "upsert_twin",
        internal = true,
        description = "A twin root (a directory URI with a trailing slash).",
        sql = "INSERT INTO twin (owner_row, position, id, root_uri, design_revision) SELECT row_id, (SELECT coalesce(max(position), -1) + 1 FROM twin WHERE owner_row = sources.row_id), :twin_id, :root_uri, :design_revision FROM sources WHERE owner_row = 1 ON CONFLICT (id) DO UPDATE SET root_uri = excluded.root_uri, design_revision = excluded.design_revision",
      },
      {
        name = "upsert_floor",
        internal = true,
        sql = "INSERT INTO floor (owner_row, position, id, name, floor_number) VALUES (1, (SELECT coalesce(max(position), -1) + 1 FROM floor WHERE owner_row = 1), :floor_id, :floor_name, :floor_number) ON CONFLICT (id) DO UPDATE SET name = excluded.name, floor_number = excluded.floor_number",
      },
      {
        name = "upsert_space",
        internal = true,
        sql = "INSERT INTO space (owner_row, position, id, name, net_floor_area_sqm) VALUES (1, (SELECT coalesce(max(position), -1) + 1 FROM space WHERE owner_row = 1), :space_id, :space_name, :area) ON CONFLICT (id) DO UPDATE SET name = excluded.name, net_floor_area_sqm = excluded.net_floor_area_sqm",
      },
      {
        name = "set_space_member",
        internal = true,
        description = "A space has at least one member: its floor.",
        sql = "INSERT INTO space_member (owner_row, position, floor_id, whole_floor, area_sqm) SELECT row_id, 0, :member_floor_id, 0, :area FROM space WHERE id = :space_id ON CONFLICT (owner_row, position) DO UPDATE SET floor_id = excluded.floor_id, whole_floor = excluded.whole_floor, area_sqm = excluded.area_sqm",
      },
      {
        name = "insert_reference",
        internal = true,
        description = "A version-pinned reference to a drive file. The project REFERENCES assets (node + version + digest); it never packages them.",
        sql = "INSERT INTO asset_reference (record_key, owner_row, position, role, name, storage, node_id, version_id, sha256) VALUES (:record_key, 1, (SELECT coalesce(max(position), -1) + 1 FROM asset_reference WHERE owner_row = 1), :role, :name, 'drive', :node_id, :version_id, :sha256) ON CONFLICT (record_key) DO UPDATE SET role = excluded.role, name = excluded.name, node_id = excluded.node_id, version_id = excluded.version_id, sha256 = excluded.sha256",
      },
      {
        name = "insert_still",
        internal = true,
        sql = "INSERT INTO deliverable (owner_row, position, id, kind, purpose, state, name, twin_id, design_revision) VALUES (1, (SELECT coalesce(max(position), -1) + 1 FROM deliverable WHERE owner_row = 1), :deliverable_id, 'still', 'look', 'pendingCamera', :deliverable_name, :twin_id, :design_revision)",
      },
      {
        name = "insert_still_camera",
        internal = true,
        description = "A still deliverable has its still-camera object.",
        sql = "INSERT INTO still_camera (owner_row, sequence_camera_prim, frame, output_name) SELECT row_id, :camera_prim, :frame, :output_name FROM deliverable WHERE id = :deliverable_id",
      },
      {
        name = "insert_media_version",
        internal = true,
        description = "A finished render output, version-pinned on the drive. The producer key dedupes identical re-deliveries (no row, no revision); a conflicting one sets position -1, which the schema's CHECK refuses, so the whole transaction fails.",
        sql = "INSERT INTO media_version (owner_row, position, id, deliverable_id, design_revision, created_at, role, producer_environment, producer_system, producer_job_id, producer_output_id, artifact_storage, artifact_node_id, artifact_version_id, artifact_sha256) VALUES (1, (SELECT coalesce(max(position), -1) + 1 FROM media_version WHERE owner_row = 1), :media_id, :deliverable_id, :design_revision, :created_at, :role, :env, :system, :job, :output, 'drive', :node_id, :version_id, :sha256) ON CONFLICT (producer_environment, producer_system, producer_job_id, producer_output_id, role) DO UPDATE SET position = -1 WHERE NOT (media_version.id IS excluded.id AND media_version.deliverable_id IS excluded.deliverable_id AND media_version.design_revision IS excluded.design_revision AND media_version.artifact_node_id IS excluded.artifact_node_id AND media_version.artifact_version_id IS excluded.artifact_version_id) RETURNING id",
      },
      {
        name = "bump_revision",
        internal = true,
        description = "changes() is the row count of the step before, so this follows the operation's last domain step. Upserts count 1 even when nothing changed; only a deduplicated media insert counts 0.",
        sql = "UPDATE manifest SET revision = revision + 1, updated_at = :at WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_project",
        internal = true,
        description = "Fixed log rows per operation: a caller cannot log a change it did not make. Collections are the drive_records view's.",
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'project.created', 'projects', :project_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_twin",
        internal = true,
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'twin.updated', 'projects', :twin_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_floor",
        internal = true,
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'floor.updated', 'floors', :floor_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_floors",
        internal = true,
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'floors.updated', 'floors', '*', :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_space",
        internal = true,
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'space.updated', 'spaces', :space_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_reference",
        internal = true,
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'reference.updated', 'references', :record_key, :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_deliverable",
        internal = true,
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'deliverable.created', 'deliverables', :deliverable_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
      {
        name = "log_media",
        internal = true,
        sql = "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) SELECT revision, 'media.created', 'media', :media_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0",
      },
    },
    operations = {
      {
        name = "seed_project",
        description = "Create the project: format provenance, manifest at revision 1, project row, drive source, change-log row 1 (managers; the create wizard calls it once).",
        params = {
          "at",
          "project_id",
          "project_name",
          "line1",
          "locality",
          "region",
          "postcode",
          "country",
          "lat",
          "lon",
          "pin_source",
          "drive_folder_node_id",
          "created_release",
        },
        steps = {
          {
            statement = "seed_format_meta",
          },
          {
            statement = "seed_manifest",
          },
          {
            statement = "insert_project",
          },
          {
            statement = "seed_sources",
          },
          {
            statement = "log_project",
          },
        },
        min_role = "manager",
      },
      {
        name = "set_twin",
        description = "Link or update the project's twin root (managers).",
        params = { "twin_id", "root_uri", "design_revision", "at" },
        steps = {
          {
            statement = "upsert_twin",
          },
          {
            statement = "bump_revision",
          },
          {
            statement = "log_twin",
          },
        },
        min_role = "manager",
      },
      {
        name = "set_floor",
        description = "Designer: add or edit one floor.",
        params = { "floor_id", "floor_name", "floor_number", "at" },
        steps = {
          {
            statement = "upsert_floor",
          },
          {
            statement = "bump_revision",
          },
          {
            statement = "log_floor",
          },
        },
      },
      {
        name = "set_floors",
        description = "Designer: add or edit many floors in one change (one commit, one revision).",
        params = { "floors", "at" },
        steps = {
          {
            statement = "upsert_floor",
            each = "floors",
          },
          {
            statement = "bump_revision",
          },
          {
            statement = "log_floors",
          },
        },
      },
      {
        name = "set_space",
        description = "Designer: add or edit a space and the floor it is on.",
        params = { "space_id", "space_name", "area", "member_floor_id", "at" },
        steps = {
          {
            statement = "upsert_space",
          },
          {
            statement = "set_space_member",
          },
          {
            statement = "bump_revision",
          },
          {
            statement = "log_space",
          },
        },
      },
      {
        name = "add_reference",
        description = "Designer: reference a drive file at an exact version (node id, version id, SHA-256).",
        params = { "record_key", "role", "name", "node_id", "version_id", "sha256", "at" },
        steps = {
          {
            statement = "insert_reference",
          },
          {
            statement = "bump_revision",
          },
          {
            statement = "log_reference",
          },
        },
      },
      {
        name = "add_still",
        description = "Designer: plan a still deliverable and its camera.",
        params = {
          "deliverable_id",
          "deliverable_name",
          "twin_id",
          "design_revision",
          "camera_prim",
          "frame",
          "output_name",
          "at",
        },
        steps = {
          {
            statement = "insert_still",
          },
          {
            statement = "insert_still_camera",
          },
          {
            statement = "bump_revision",
          },
          {
            statement = "log_deliverable",
          },
        },
      },
      {
        name = "record_render",
        description = "Render integration: record a finished output (idempotent per producer key).",
        params = {
          "media_id",
          "deliverable_id",
          "design_revision",
          "created_at",
          "role",
          "env",
          "system",
          "job",
          "output",
          "node_id",
          "version_id",
          "sha256",
          "at",
        },
        steps = {
          {
            statement = "insert_media_version",
          },
          {
            statement = "bump_revision",
          },
          {
            statement = "log_media",
          },
        },
      },
    },
  },
  -- schema/create.sql, byte for byte.
  schema_sql = [[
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
]],
}
-- END GENERATED

return script
