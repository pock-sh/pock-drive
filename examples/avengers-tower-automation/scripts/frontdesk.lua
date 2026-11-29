-- Avengers Tower front desk (a fictional example; see intake.lua).
--
-- Reacts to intake's "delivered" announcement by tagging the file
-- doc.kind:delivery, so the tower's people can find every delivery.

return drive.script {
  api = 1,
  title = "Avengers Tower front desk",
  description = "Tags each file the intake announces as a delivery.",
  rights = {
    { "drive.read", "binding" },
    { "tags.write", "binding", { "doc.kind" } },
  },
  actions = {},
  on = {
    ["script.intake.delivered"] = {
      run = function(ctx)
        drive.tags.add({ ctx.event.node.id }, { "doc.kind:delivery" })
        return { tagged = ctx.event.data.payload.name }
      end,
    },
  },
}
