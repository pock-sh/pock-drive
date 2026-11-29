-- Classified log: counts, per project, the files of each kind the Inbox
-- tagger has classified.
--
-- What it does: reacts to script.project.file_classified, which inbox_tagger
-- announces, and adds one to that project's count for that kind. It does
-- not know inbox_tagger and inbox_tagger does not know it: the event is all
-- they share. The counts are in this binding's store, where admins read them
-- (Admin > Scripts > the binding's store) and later runs build on them.
--
-- Safe to run twice. The drive delivers an announcement at least once (a
-- delivery runs again after a failure, and the tagger may announce a file
-- again after a retry), so the counts and the files already counted are one
-- value in the store, written in one call: a run that stops before writing
-- it changed nothing, and its retry counts the file once; a run that wrote
-- it has counted the file, and any later delivery of the same file is
-- skipped. A file is remembered for a day (a hook is not delivered an event
-- older than that) and at most the last 300 files.
--
-- Bound to: the Projects folder. Runs on its own (no one clicks).
--
-- Rights (what an admin approves, and why):
--   store                              binding               keep the counts between runs

local REMEMBER = 300 -- files remembered, to skip one announced twice (a value is at most 64 KiB)
local REMEMBER_DAYS = 1 -- and for how long: a hook gets no event older than a day

local function count(ctx)
  local file, kind = ctx.event.node, ctx.event.data.payload.kind
  local project = ctx.event.node.path:match("^[^/]+")
  -- One value, { counts = {project = {kind = n}}, seen = {{id, at}...} },
  -- read and written whole: the count and "this file is counted" are saved
  -- together or not at all.
  local log = drive.store.get("log") or {}
  local counts, seen = log.counts or {}, log.seen or {}
  for _, s in ipairs(seen) do
    if s.id == file.id then
      return { skipped = "already counted" }
    end
  end
  counts[project] = counts[project] or {}
  counts[project][kind] = (counts[project][kind] or 0) + 1
  local now = time.now()
  local cutoff = time.add(now, { days = -REMEMBER_DAYS })
  local kept = {}
  for _, s in ipairs(seen) do
    if s.at >= time.format(cutoff, "%Y-%m-%dT%H:%M:%SZ", "UTC") then
      kept[#kept + 1] = s
    end
  end
  kept[#kept + 1] = { id = file.id, at = time.format(now, "%Y-%m-%dT%H:%M:%SZ", "UTC") }
  while #kept > REMEMBER do
    table.remove(kept, 1)
  end
  drive.store.set("log", { counts = counts, seen = kept })
  return { project = project, kind = kind, count = counts[project][kind] }
end

return drive.script {
  api = 1,
  title = "Classified log",
  description = "Counts, per project and kind of document, the Inbox files the tagger classified.",
  owner = "pock-projects",
  rights = {
    { "store", "binding" },
  },
  actions = {},
  on = {
    ["script.project.file_classified"] = { run = count },
  },
}
