package e2e

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// Coordinator S4: a preview's plan reads as sentences. Every previewable
// operation is planned once on real items (and a link of each mode, two
// tags at once), and once more on items the same preview plans to make
// (placeholders); every summary and every sentence is printed (go test -v)
// and none shows a raw glob, a raw id, a placeholder or a wrong article
// ("a upload").
func TestScriptsPlanSentencesReadNaturally(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	f1Databases(t, e)
	a := e.as(admin)
	tower := a.mkdir(a.root(), "Avengers Tower")
	inbox := a.mkdir(tower, "Inbox")
	db := createDB(a, inbox, "todo.sqlite")["node_id"].(string)
	file := a.upload(inbox, "floor plan.pdf", "application/pdf", []byte("%PDF-1.4"))["id"].(string)

	cases := map[string]string{}
	for name, body := range previewPathActions {
		cases[name] = body
	}
	cases["upload link"] = `try(drive.links.create, ctx.input.y, { mode = "upload" })`
	cases["download link"] = `try(drive.links.create, ctx.input.x, { mode = "download" })`
	cases["two tags"] = `try(drive.tags.add, { ctx.input.x }, { "doc.kind:plan", "project.phase:design" })`
	cases["placeholders"] = `(function()
      local f = drive.folders.ensure(ctx.input.y, "Stark Wing")
      local g = drive.folders.ensure_path(f.id, { "Level 1", "Lobby" })
      drive.tags.add({ f.id, g.id }, { "doc.kind:plan" })
      drive.links.create(f.id, { mode = "upload" })
      drive.events.emit("noticed", f.id, { n = 1 })
      drive.db.create(f.id, "wing.sqlite")
      drive.nodes.rename(g.id, "Main lobby")
      drive.nodes.move(g.id, ctx.input.y)
      drive.nodes.trash(f.id)
      return {} end)()`
	var names []string
	for k := range cases {
		names = append(names, k)
	}
	slices.Sort(names)
	var acts []string
	for i, k := range names {
		acts = append(acts, `a`+itoa(i)+` = { label = "A", who = who, form = form, run = function(ctx) return `+cases[k]+` end },`)
	}
	src := f1Header + `
return drive.script {
  api = 1, title = "Sentences",
  rights = { { "drive.read", "binding" }, { "drive.move", "binding" }, { "drive.rename", "binding" }, { "drive.trash", "binding" },
    { "drive.create", "binding" }, { "tags.write", "binding" }, { "links.create", "binding" }, { "db.run", "binding:**/*.sqlite", { "statement:add" } },
    { "db.create", "binding" }, { "events.emit", "binding", { "noticed" } }, { "store", "binding" } },
  events = { namespace = "sentences", emits = { noticed = { about = "the Stark wing was noticed" } } },
  actions = {
    ` + strings.Join(acts, "\n    ") + `
  },
}`
	_, binds := bindScript(t, a, "sentences", src, tower)

	uuidRe := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	badArticle := regexp.MustCompile(`(?i)\ba [aeiou]|\ban [^aeiou\s“]`)
	check := func(where, text string) {
		t.Helper()
		switch {
		case uuidRe.MatchString(text):
			t.Errorf("%s: a raw id: %q", where, text)
		case strings.Contains(text, scriptapi.PlaceholderPrefix):
			t.Errorf("%s: a placeholder: %q", where, text)
		case strings.ContainsAny(text, "*?[") || strings.Contains(text, "binding:"):
			t.Errorf("%s: a raw glob: %q", where, text)
		case badArticle.MatchString(text):
			t.Errorf("%s: a wrong article: %q", where, text)
		case text == "" || !unicode.IsUpper([]rune(text)[0]):
			t.Errorf("%s: not a sentence: %q", where, text)
		}
	}
	input := map[string]any{"x": db, "y": inbox}
	// The script makes a link for real, so revoking one has one to revoke.
	real := a.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+binds[0]+"/a"+itoa(slices.Index(names, "download link"))+"/runs",
		map[string]any{"input": input})
	if res := mapOf(real["result"]); res == nil || res["ok"] == false {
		t.Fatalf("the real link: %v", real)
	}
	linkID, _ := mapOf(mapOf(real["result"])["v"])["id"].(string)
	shown := 0
	for i, k := range names {
		in := input
		if k == "drive.nodes.move" || k == "drive.nodes.rename" || k == "drive.nodes.trash" {
			// A database is protected from these: they act on a file.
			in = map[string]any{"x": file, "y": inbox}
		}
		if k == "drive.links.revoke" {
			in = map[string]any{"x": linkID, "y": inbox}
		}
		r := a.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+binds[0]+"/a"+itoa(i)+"/runs",
			map[string]any{"input": in, "preview": true})
		plan := mapOf(r["plan"])
		items := list(plan["items"])
		if len(items) == 0 {
			if res := mapOf(r["result"]); res != nil && res["ok"] == false {
				t.Errorf("%s planned nothing: %v", k, res)
			}
			continue
		}
		shown++
		sentence, _ := plan["sentence"].(string)
		t.Logf("%s: %s", k, sentence)
		check(k+" sentence", sentence)
		if !strings.HasSuffix(sentence, ".") {
			t.Errorf("%s: %q", k, sentence)
		}
		for _, it := range items {
			s, _ := it["summary"].(string)
			t.Logf("    %s", s)
			check(k+" "+it["op"].(string), s)
		}
	}
	if shown != len(names) {
		t.Fatalf("%d of %d cases planned something", shown, len(names))
	}
}
