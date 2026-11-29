package scriptapi

// Causes are the built-in event types each write operation can cause,
// for Admin › Scripts' "can trigger" graph (spec §6.2): drawn from
// declarations and rights only, never from runs. "script.*" stands for
// the script's own declared events.
var Causes = map[string][]string{
	"drive.nodes.move":          {"node.moved"},
	"drive.nodes.rename":        {"node.renamed"},
	"drive.nodes.trash":         {"node.trashed"},
	"drive.folders.create":      {"folder.created"},
	"drive.folders.ensure":      {"folder.created"},
	"drive.folders.ensure_path": {"folder.created"},
	"drive.tags.add":            {"node.tagged"},
	"drive.tags.remove":         {"node.untagged"},
	"drive.links.create":        {"link.created"},
	"drive.links.revoke":        {"link.revoked"},
	"drive.db.run":              {"database.committed"},
	"drive.db.create":           {"file.created", "database.committed"},
	"drive.events.emit":         {"script.*"},
	"drive.store.set":           {},
	"drive.store.delete":        {},
}
