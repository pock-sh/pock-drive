package e2e

// Workstream F1's non-interference registrations (docs/scripts-v2-spec.md
// §4.3, §8 F1): a probe for each read operation (it must leave nothing an
// observer can tell apart, whatever the clicker can see), a control for each
// write (a write made only in the world where the clicker sees Team must be
// told apart, and its preview must not be), and, for writes, a "no write
// taken" probe: the write tried on an item in Team, which the clicker (a
// viewer) may not change in either world, must leave the worlds alike.
//
// Controls run with drive.write_beyond_caller (the clicker is a viewer).
// What a control makes is made in BOTH worlds by a folder it creates
// first, so the only difference is the operation itself, and the
// harness's reset (which deletes the folders runs made) takes it away.

func init() {
	beyond := `{ "drive.write_beyond_caller", "binding" }`
	create := `{ "drive.create", "binding" }`
	const open = `drive.nodes.find(ctx.binding.folder_id, "Open").id`
	const teamFile = `(drive.nodes.find(ctx.binding.folder_id, "Team/team.txt") or {}).id or ctx.input.x`

	// ---- move, rename, trash ----
	move := `{ "drive.move", "binding" }`
	niRegisterControl("f1_move", []string{"drive.nodes.move"}, []string{create, move, beyond},
		`act(function(ctx)
      local f = drive.folders.ensure(ctx.binding.folder_id, "Moving")
      if team(ctx) then drive.nodes.move(f.id, `+open+`) end
      return {}
    end)`)
	niRegisterProbe("f1_move_refused", []string{"drive.nodes.move"}, []string{move},
		`act(function(ctx)
      local ok = pcall(drive.nodes.move, `+teamFile+`, `+open+`)
      if ok then return { moved = true } end
      return {}
    end)`)

	rename := `{ "drive.rename", "binding" }`
	niRegisterControl("f1_rename", []string{"drive.nodes.rename"}, []string{create, rename, beyond},
		`act(function(ctx)
      local f = drive.folders.ensure(ctx.binding.folder_id, "Renaming")
      if team(ctx) then drive.nodes.rename(f.id, "Renamed") end
      return {}
    end)`)
	niRegisterProbe("f1_rename_refused", []string{"drive.nodes.rename"}, []string{rename},
		`act(function(ctx)
      local ok = pcall(drive.nodes.rename, `+teamFile+`, "renamed.txt")
      if ok then return { renamed = true } end
      return {}
    end)`)

	trash := `{ "drive.trash", "binding" }`
	niRegisterControl("f1_trash", []string{"drive.nodes.trash"}, []string{create, trash, beyond},
		`act(function(ctx)
      local f = drive.folders.ensure(ctx.binding.folder_id, "Trashing")
      if team(ctx) then drive.nodes.trash(f.id) end
      return {}
    end)`)
	// trash { if_empty = true } (external review 2026-11, finding E): a
	// write only in the world where the clicker sees Team. Before it, in
	// both worlds, the refusal of a folder that is not empty (Open holds
	// files in both; controls run with write_beyond_caller, so the refusal
	// is the drive's emptiness check, not the caller rule): it must leave
	// nothing that differs beyond the control's own write. A probe can't
	// hold write_beyond_caller (the probing script carries every probe's
	// rights), so the "no write taken" case is f1_trash_if_empty_refused,
	// under the caller rule.
	niRegisterControl("f1_trash_if_empty", []string{"drive.nodes.trash"}, []string{create, trash, beyond},
		`act(function(ctx)
      local ok, e = pcall(drive.nodes.trash, `+open+`, { if_empty = true })
      if ok or e.code ~= "conflict" then error("a folder with files in it was trashed or refused oddly") end
      local f = drive.folders.ensure(ctx.binding.folder_id, "Emptying")
      if team(ctx) then drive.nodes.trash(f.id, { if_empty = true }) end
      return {}
    end)`)
	niRegisterProbe("f1_trash_if_empty_refused", []string{"drive.nodes.trash"}, []string{trash},
		`act(function(ctx)
      local ok = pcall(drive.nodes.trash, `+teamFile+`, { if_empty = true })
      local ok2 = pcall(drive.nodes.trash, `+open+`, { if_empty = true })
      return { a = ok, b = ok2 }
    end)`)
	niRegisterProbe("f1_trash_refused", []string{"drive.nodes.trash"}, []string{trash},
		`act(function(ctx)
      local ok = pcall(drive.nodes.trash, `+teamFile+`)
      if ok then return { trashed = true } end
      return {}
    end)`)

	// ---- tags ----
	tagsW := `{ "tags.write", "binding", { "f1" } }`
	niRegisterProbe("f1_tags_list", []string{"drive.tags.list"}, nil,
		`act(function(ctx)
      local ok, t = pcall(drive.tags.list, `+teamFile+`)
      if ok then return { n = #t.tags } end
      return {}
    end)`)
	niRegisterProbe("f1_tags_suggest", []string{"drive.tags.suggest"}, nil,
		`act(function(ctx)
      local ok, s = pcall(drive.tags.suggest, `+teamFile+`)
      if ok then return { n = #s } end
      local ok2, s2 = pcall(drive.tags.suggest, drive.nodes.find(ctx.binding.folder_id, "Open/open.txt").id)
      return { n2 = ok2 and #s2 or -1 }
    end)`)
	niRegisterProbe("f1_tags_add_refused", []string{"drive.tags.add", "drive.tags.remove"}, []string{tagsW},
		`act(function(ctx)
      local a = pcall(drive.tags.add, { `+teamFile+` }, { "f1.probe" })
      local r = pcall(drive.tags.remove, { `+teamFile+` }, { "f1.probe" })
      return { a = a, r = r }
    end)`)
	niRegisterControl("f1_tags_add", []string{"drive.tags.add"}, []string{create, tagsW, beyond},
		`act(function(ctx)
      local f = drive.folders.ensure(ctx.binding.folder_id, "Tagging")
      if team(ctx) then drive.tags.add({ f.id }, { "f1.control" }) end
      return {}
    end)`)
	niRegisterControl("f1_tags_remove", []string{"drive.tags.remove"}, []string{create, tagsW, beyond},
		`act(function(ctx)
      local f = drive.folders.ensure(ctx.binding.folder_id, "Untagging")
      drive.tags.add({ f.id }, { "f1.control" })
      if team(ctx) then drive.tags.remove({ f.id }, { "f1.control" }) end
      return {}
    end)`)

	// ---- links ----
	links := `{ "links.create", "binding", { "view" } }`
	niRegisterProbe("f1_links_list", []string{"drive.links.list"}, []string{links},
		`act(function(ctx)
      local ok, l = pcall(drive.links.list, `+teamFile+`)
      if ok then return { n = #l.links } end
      return {}
    end)`)
	niRegisterProbe("f1_links_refused", []string{"drive.links.create", "drive.links.revoke"}, []string{links},
		`act(function(ctx)
      local c = pcall(drive.links.create, `+teamFile+`, { mode = "view" })
      local r = pcall(drive.links.revoke, ctx.input.x)
      return { c = c, r = r }
    end)`)
	niRegisterControl("f1_links_create", []string{"drive.links.create"}, []string{create, links, beyond},
		`act(function(ctx)
      local f = drive.folders.ensure(ctx.binding.folder_id, "Linking")
      if team(ctx) then drive.links.create(f.id, { mode = "view" }) end
      return {}
    end)`)
	niRegisterControl("f1_links_revoke", []string{"drive.links.revoke"}, []string{create, links, beyond},
		`act(function(ctx)
      local f = drive.folders.ensure(ctx.binding.folder_id, "Unlinking")
      local l = drive.links.create(f.id, { mode = "view" })
      if team(ctx) then drive.links.revoke(l.id) end
      return {}
    end)`)

	// ---- databases ----
	const todo = `drive.nodes.find(ctx.binding.folder_id, "Open/todo.sqlite").id`
	niRegisterProbe("f1_db_query", []string{"drive.db.query"}, []string{`{ "db.read", "binding" }`},
		`act(function(ctx)
      local ok, r = pcall(drive.db.query, `+todo+`, "SELECT count(*) AS n FROM sqlite_master")
      local ok2 = pcall(drive.db.query, `+teamFile+`, "SELECT 1")
      return { ok = ok, ok2 = ok2, n = ok and #r.rows or -1 }
    end)`)
	dbCreate := `{ "db.create", "binding" }`
	niRegisterProbe("f1_db_create_refused", []string{"drive.db.create"}, []string{dbCreate},
		`act(function(ctx)
      local t = drive.nodes.find(ctx.binding.folder_id, "Team")
      local ok = pcall(drive.db.create, t and t.id or ctx.input.x, "probe.sqlite", { schema_sql = "CREATE TABLE t (a)" })
      return { made = ok }
    end)`)
	// ---- text, versions, search ----
	niRegisterProbe("f1_files_text", []string{"drive.files.text"}, nil,
		`act(function(ctx)
      local ok, r = pcall(drive.files.text, `+teamFile+`, {})
      local ok2, r2 = pcall(drive.files.text, drive.nodes.find(ctx.binding.folder_id, "Open/open.txt").id, {})
      return { n = ok and #r.text or -1, n2 = ok2 and #r2.text or -1 }
    end)`)
	niRegisterProbe("f1_files_versions", []string{"drive.files.versions"}, nil,
		`act(function(ctx)
      local ok, r = pcall(drive.files.versions, `+teamFile+`)
      return { n = ok and #r or -1 }
    end)`)
	niRegisterProbe("f1_search", []string{"drive.search"}, []string{`{ "search", "binding" }`},
		`act(function(ctx)
      local ok, r = pcall(drive.search, "team", {})
      local ok2, r2 = pcall(drive.search, "", { folder = (drive.nodes.find(ctx.binding.folder_id, "Team") or {}).id or ctx.input.x })
      return { n = ok and #r.items or -1, n2 = ok2 and #r2.items or -1 }
    end)`)
	// No control for drive.db.create: the harness's reset deletes only the
	// folders runs made, and a database file in one keeps it (as for
	// drive.db.run). f1_db_create_refused is the "no write taken" case.
	niRegisterOpWhy("drive.db.create", "makes a file the harness's reset can't take away (it deletes only folders runs made); "+
		"the caller rule is proved by TestScriptsDB (refused before anything is made where the person can't add an item) "+
		"and f1_db_create_refused leaves the worlds alike")
}
