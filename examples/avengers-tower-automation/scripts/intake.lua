-- Avengers Tower intake (a fictional example; see docs/guide-scripts.md).
--
-- Bound to the tower's folder, it watches the Inbox: when someone puts a
-- file there, it announces "delivered" on that file. It changes nothing
-- itself; other scripts decide what a delivery means (frontdesk.lua tags
-- it). Hooks run only when automation is on (DRIVE_SCRIPTS_AUTOMATION).
--
-- Bundle both scripts with release.json beside them:
--   tar -czf avengers-tower-automation.tar.gz release.json scripts
-- and upload it in Admin › Scripts.

return drive.script {
  api = 1,
  title = "Avengers Tower intake",
  description = "Announces each file that arrives in the Inbox.",
  rights = {
    { "drive.read", "binding" },
    { "events.emit", "binding", { "delivered" } },
  },
  events = {
    namespace = "intake",
    emits = { delivered = { about = "a file arrived in the Inbox" } },
  },
  actions = {},
  on = {
    ["file.created"] = {
      where = { under = "Inbox" },
      run = function(ctx)
        drive.events.emit("delivered", ctx.event.node.id, { name = ctx.event.node.name })
        return { announced = ctx.event.node.name }
      end,
    },
  },
}
