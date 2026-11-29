-- Avengers Tower (a fictional example; see docs/guide-scripts.md).
--
-- Bound to a project folder, it adds an "Add floor" button there. An
-- editor of that folder (or an admin) types a floor name, and the script
-- makes Floors/<name>, reusing the folder if it is already there.
--
-- Bundle it with release.json beside it:
--   tar -czf avengers-tower-scripts.tar.gz release.json scripts
-- and upload it in Admin › Scripts.

local function add_floor(ctx)
  local floors = drive.folders.ensure(ctx.binding.folder_id, "Floors")
  local floor, created = drive.folders.ensure(floors.id, ctx.input.floor)
  log.info("floor ready", { name = floor.name, created = created })
  return { folder = floor.id, path = floor.path, created = created }
end

return drive.script {
  api = 1,
  title = "Avengers Tower floors",
  description = "Makes a folder for each new floor of the tower.",
  rights = {
    { "drive.read", "binding" },
    { "drive.create", "binding" },
  },
  actions = {
    add_floor = {
      label = "Add floor",
      icon = "building",
      placement = { "toolbar", "new_menu" },
      who = { run = { min_role = "editor" } },
      form = {
        { name = "floor", type = "text", label = "Floor name", required = true,
          max_length = 40, pattern = "^[A-Za-z0-9 -]+$" },
      },
      run = add_floor,
    },
  },
}
