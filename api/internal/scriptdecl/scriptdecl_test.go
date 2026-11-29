package scriptdecl

import (
	"encoding/json"
	"strings"
	"testing"
)

const good = `{"api":1,"title":"Tower setup","rights":[["drive.read","binding"],["drive.create","binding"]],
 "actions":{"make_floor":{"label":"Make floor","run":{"$fn":true},
   "who":{"run":{"min_role":"editor","groups":["7D3F2A10-0000-4000-8000-000000000001"]}},
   "form":[{"name":"floor","type":"text","label":"Floor name","required":true,"max_length":40,"pattern":"^[A-Za-z0-9 ]+$"},
           {"name":"count","type":"number","label":"Count","integer":true,"min":1,"max":10}]}}}`

func TestParseGood(t *testing.T) {
	d, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	a := d.Actions["make_floor"]
	if d.Title != "Tower setup" || len(d.Rights) != 2 || a.Where != "anchor" || a.Placement[0] != "toolbar" {
		t.Fatalf("%+v", d)
	}
	if a.Who.Run.MinRole != "editor" || a.Who.Run.Groups[0] != "7d3f2a10-0000-4000-8000-000000000001" || a.Who.See.MinRole != "editor" {
		t.Fatalf("who %+v", a.Who)
	}
}

func TestParseDefaultGateIsAdmins(t *testing.T) {
	d, err := Parse([]byte(`{"api":1,"title":"T","actions":{"go":{"label":"Go","run":{"$fn":true}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	w := d.Actions["go"].Who
	if !w.Run.Admins || !w.See.Admins || w.Run.MinRole != "" {
		t.Fatalf("%+v", w)
	}
}

func TestParseRefuses(t *testing.T) {
	cases := []struct{ decl, want string }{
		{`{"title":"T","actions":{}}`, "api"},
		{`{"api":2,"title":"T","actions":{}}`, "api 2 is not supported"},
		{`{"api":1.5,"title":"T","actions":{}}`, "api 1.5 is not supported"},
		{`{"api":"1","title":"T","actions":{}}`, "must be a number"},
		{`{"api":1,"title":"T","actions":{},"extra":1}`, "extra: unknown field"},
		{`{"api":1,"title":"T","actions":{},"hooks":{}}`, "hooks are declared as on"},
		{`{"api":1,"title":"T","actions":{},"wizards":{}}`, "a wizard is an action with steps"},
		{`{"api":1,"actions":{}}`, "title: is required"},
		{`{"api":1,"title":"T"}`, "actions: is required"},
		{`{"api":1,"title":"T","actions":{"Go!":{"label":"x","run":{"$fn":true}}}}`, "an action's name"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x"}}}`, "run: must be the function"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":"no"}}}`, "run: must be the function"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"colour":"red"}}}`, "colour: unknown field"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"wizard":"w"}}}`, "a wizard is an action with steps"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"who":{"min_role":"editor"}}}}`, "who has two parts"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"who":{"run":{"min_role":"boss"}}}}}`, "min_role: must be"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"who":{"run":{"principals":["admins"]}}}}}`, "must be an id"},
		// A group by name (G1), but not one no name could be.
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"who":{"run":{"groups":["ad\nmins"]}}}}}`, "must be a group's id or its name"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"placement":"roof"}}}`, "unknown placement"},
		{`{"api":1,"title":"T","rights":[["drive.shortcuts.create","binding"]],"actions":{}}`, "not available on this drive yet"},
		{`{"api":1,"title":"T","rights":[["drive.delete","binding"]],"actions":{}}`, "unknown right"},
		{`{"api":1,"title":"T","rights":[["drive.read","binding:../x"]],"actions":{}}`, "not allowed in a path"},
		{`{"api":1,"title":"T","rights":[["drive.read","binding:/abs"]],"actions":{}}`, "a path under the bound folder"},
		{`{"api":1,"title":"T","rights":[["drive.read","binding:a**"]],"actions":{}}`, "whole path segment"},
		{`{"api":1,"title":"T","rights":[["drive.read","node:nope"]],"actions":{}}`, "item id"},
		{`{"api":1,"title":"T","rights":[["drive.read","everywhere"]],"actions":{}}`, "unknown scope"},
		{`{"api":1,"title":"T","rights":[["db.run","binding"]],"actions":{}}`, "must name the operations"},
		{`{"api":1,"title":"T","rights":[["drive.read"]],"actions":{}}`, `must be { "right", "scope" }`},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"form":[{"name":"a","type":"file","label":"A"}]}}}`, "type: must be one of"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"form":[{"name":"a","type":"text","label":"A","pattern":"(?=x)"}]}}}`, "not a valid pattern"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"form":[{"name":"a","type":"select","label":"A"}]}}}`, "a select needs options"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"form":[{"name":"a","type":"text","label":"A"},{"name":"a","type":"text","label":"B"}]}}}`, "a second field"},
		{`[1,2]`, "drive.script"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.decl))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n  got %v, want %q", c.decl, err, c.want)
		}
	}
}

func TestEveryRightHasASentence(t *testing.T) {
	for _, r := range Grantable {
		if s := Sentence(Right{Name: r, Scope: "binding"}); s == "" || strings.HasPrefix(s, r) {
			t.Errorf("right %s has no sentence", r)
		}
	}
	for _, c := range []struct {
		r    Right
		want string
	}{
		{Right{Name: "drive.create", Scope: "binding:*/Models"}, "Create folders in “Models” in each folder directly inside the folder it is attached to"},
		{Right{Name: "drive.trash", Scope: "binding"}, "Trash items in the folder it is attached to: they go to the trash, where they can be restored, and are never deleted for good; trashing a folder takes everything in it, even items the person running it cannot see"},
		{Right{Name: "db.run", Scope: "binding:Data/*.sqlite", Only: []string{"add", "statement:remove"}}, "Change databases in items named like “*.sqlite” directly inside “Data” in the folder it is attached to, and any database later placed at that path, only with add and statement:remove; it may run these operations even where a database keeps them for its managers or for people it names"},
	} {
		if s := Sentence(c.r); s != c.want {
			t.Errorf("%v:\n got %q\nwant %q", c.r, s, c.want)
		}
	}
}

// Spec S-03: the third element narrows a right; required lists must be
// given, refused ones may not; entries for the same right and scope merge.
func TestParseRightsOnly(t *testing.T) {
	decl := func(rights string) string {
		return `{"api":1,"title":"T","rights":[` + rights + `],"actions":{}}`
	}
	d, err := Parse([]byte(decl(`["tags.write","binding",["doc.kind","doc.stage"]],["tags.write","binding",["doc.kind","x.y"]],` +
		`["db.run","binding:*/data.sqlite",["add","statement:remove"]],["links.create","binding",["view"]],["links.create","binding"],` +
		`["drive.move","binding"],["drive.trash","binding:Out"],["store","binding"],["actions.call","binding",["scripts/a.lua#go","other:scripts/b.lua#make_floor"]]`)))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(d.Rights)
	want := `[{"right":"tags.write","scope":"binding","only":["doc.kind","doc.stage","x.y"]},` +
		`{"right":"db.run","scope":"binding:*/data.sqlite","only":["add","statement:remove"]},{"right":"links.create","scope":"binding"},` +
		`{"right":"drive.move","scope":"binding"},{"right":"drive.trash","scope":"binding:Out"},{"right":"store","scope":"binding"},` +
		`{"right":"actions.call","scope":"binding","only":["scripts/a.lua#go","other:scripts/b.lua#make_floor"]}]`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	// Stored rights read back, and so do approval rights written as lists.
	var back []Right
	if err := json.Unmarshal(got, &back); err != nil || !back[0].Equal(d.Rights[0]) {
		t.Fatalf("%v %v", err, back)
	}
	var listed []Right
	if err := json.Unmarshal([]byte(`[["db.run","binding",["add"]],["drive.read","binding"]]`), &listed); err != nil ||
		len(listed) != 2 || listed[0].Only[0] != "add" || listed[1].Only != nil {
		t.Fatalf("%v %v", err, listed)
	}
	for _, c := range []struct{ rights, want string }{
		{`["drive.read","binding",["x"]]`, "takes no third element"},
		{`["drive.trash","binding",["x"]]`, "takes no third element"},
		{`["events.emit","binding"]`, "must name the event names"},
		{`["actions.call","binding"]`, "must name"},
		{`["db.run","binding",[]]`, "lists 1 to"},
		{`["db.run","binding",["drop table"]]`, "not an operation"},
		// Review 2, Medium 5: db.run names its databases by path.
		{`["db.run","binding",["add"]]`, "path pattern"},
		{`["db.run","binding:**",["add"]]`, "path pattern"},
		{`["db.run","binding:**/*",["add"]]`, "path pattern"},
		{`["db.run","node:6a3e1f0e-0000-4000-8000-000000000000",["add"]]`, "path pattern"},
		{`["links.create","binding",["edit"]]`, "not a link mode"},
		{`["tags.write","binding",["Doc Kind"]]`, "not a tag name"},
		{`["actions.call","binding",["go"]]`, "not an action"},
		{`["store","binding:Sub"]`, "scope must be binding"},
		{`["drive.folders.create","binding"]`, "now called drive.create"},
		{`["events.emit","binding",["done"]]`, "not declared under events.emits"},
	} {
		if _, err := Parse([]byte(decl(c.rights))); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.rights, err, c.want)
		}
	}
	for _, c := range []struct{ decl, want string }{
		{`{"api":1,"title":"T","operations":["add"],"actions":{}}`, "named by its db.run right"},
		{`{"api":1,"title":"T","statements":["add"],"actions":{}}`, "named by its db.run right"},
		// Hooks, schedules and events are workstream F2's (decl_triggers_test.go).
		{`{"api":1,"title":"T","on":{"tags.changed":{"run":{"$fn":true}}},"actions":{}}`, "unknown event type"},
		{`{"api":1,"title":"T","every":{"x":{"cron":"* * * * *","run":{"$fn":true}}},"actions":{}}`, "more often than every 5 minutes"},
		{`{"api":1,"title":"T","events":{},"actions":{}}`, "events.namespace: is required"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"steps":[]}}}`, "lists 1 to 10 steps"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"form":[{"name":"a","type":"choice","label":"A","options":["x"]}]}}}`, "use select"},
		{`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"form":[{"name":"a","type":"boolean","label":"A"}]}}}`, "use checkbox"},
	} {
		if _, err := Parse([]byte(c.decl)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.decl, err, c.want)
		}
	}
	d, err = Parse([]byte(`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"who":{"run":{"admins":true,"automations":true}}}}}`))
	if err != nil || !d.Actions["go"].Who.Run.Automations {
		t.Fatalf("%v %+v", err, d)
	}
}

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		glob string
		rel  string
		ok   bool
	}{
		{"*", "A", true}, {"*", "A/B", false}, {"*", "", false},
		{"**", "", true}, {"**", "A/B/C", true},
		{"*/Models", "Tower/Models", true}, {"*/Models", "Tower/Renders", false}, {"*/Models", "Tower/Models/x", false},
		{"*/Models/**", "Tower/Models/x/y", true}, {"*/Models/**", "Tower/Models", true},
		{"*.sqlite", "project.sqlite", true}, {"**/*.sqlite", "a/b/project.sqlite", true},
	}
	for _, c := range cases {
		var rel []string
		if c.rel != "" {
			rel = strings.Split(c.rel, "/")
		}
		if got := MatchGlob(c.glob, rel); got != c.ok {
			t.Errorf("%s ~ %s: %v", c.glob, c.rel, got)
		}
	}
}

func TestCompare(t *testing.T) {
	prev, _ := Parse([]byte(good))
	next, _ := Parse([]byte(strings.Replace(strings.Replace(good, `["drive.create","binding"]`, `["drive.create","binding"],["drive.read","binding:*"]`, 1),
		`"min_role":"editor"`, `"min_role":"viewer"`, 1)))
	ch := Compare(prev, next)
	if len(ch.AddedRights) != 1 || ch.AddedRights[0].Scope != "binding:*" || len(ch.UnchangedRights) != 2 || len(ch.WhoChanged) != 1 {
		t.Fatalf("%+v", ch)
	}
	if first := Compare(nil, prev); !first.FirstVersion || len(first.AddedRights) != 2 || len(first.AddedActions) != 1 {
		t.Fatalf("%+v", first)
	}
}

func TestRuleAdmits(t *testing.T) {
	alice := Person{ID: "A1", Rank: 3, Groups: []string{"g1"}, Can: map[string]bool{"read": true, "write": true}}
	cases := []struct {
		r  Rule
		ok bool
	}{
		{Rule{}, false},
		{Rule{Admins: true}, false},
		{Rule{MinRole: "editor"}, true},
		{Rule{MinRole: "manager"}, false},
		{Rule{Can: "write"}, true},
		{Rule{Can: "manage"}, false},
		{Rule{Groups: []string{"g2", "g1"}}, true},
		{Rule{Principals: []string{"a1"}}, true},
	}
	for _, c := range cases {
		if got := c.r.AdmitsBoth(alice, alice); got != c.ok {
			t.Errorf("%+v: %v", c.r, got)
		}
	}
	if admin := (Person{Admin: true}); !(Rule{Admins: true}).AdmitsBoth(admin, admin) {
		t.Error("admin")
	}
}

func TestValidateInput(t *testing.T) {
	d, _ := Parse([]byte(good))
	form := d.Actions["make_floor"].Form
	in, probs := ValidateInput(form, json.RawMessage(`{"floor":" Level 3 ","count":2}`))
	if len(probs) != 0 || in.Values["floor"] != "Level 3" {
		t.Fatalf("%v %v", probs, in)
	}
	for _, bad := range []string{`{"count":2}`, `{"floor":"L/3"}`, `{"floor":"x","count":2.5}`, `{"floor":"x","count":11}`,
		`{"floor":"x","other":1}`, `{"floor":` + `"` + strings.Repeat("y", 41) + `"}`, `[1]`, `{"floor":"x","count":1e400}`} {
		if _, probs := ValidateInput(form, json.RawMessage(bad)); len(probs) == 0 {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, probs := ValidateInput(form, json.RawMessage(`{"floor":"`+strings.Repeat("y", MaxInputBytes)+`"}`)); len(probs) == 0 {
		t.Error("oversize input accepted")
	}
}

func TestRisk(t *testing.T) {
	d, _ := Parse([]byte(good))
	if RiskOf(d).Level != "low" {
		t.Error(RiskOf(d))
	}
	d.Rights = append(d.Rights, Right{Name: "drive.read", Scope: "node:7d3f2a10-0000-4000-8000-000000000001"})
	if RiskOf(d).Level != "high" {
		t.Error(RiskOf(d))
	}
	// Second review M-c: reading beyond the person running it is medium
	// alone, high with any write right (drive or database).
	for _, c := range []struct {
		rights []Right
		level  string
	}{
		{[]Right{{Name: "drive.read", Scope: "binding"}, {Name: ReadBeyondCaller, Scope: "binding"}}, "medium"},
		{[]Right{{Name: "drive.read", Scope: "binding"}, {Name: ReadBeyondCaller, Scope: "binding"}, {Name: "drive.create", Scope: "binding:Out"}}, "high"},
		{[]Right{{Name: ReadBeyondCaller, Scope: "binding"}, {Name: "db.run", Scope: "binding"}}, "high"},
		{[]Right{{Name: "drive.create", Scope: "binding"}, {Name: WriteBeyondCaller, Scope: "binding"}}, "medium"},
	} {
		r := RiskOf(&Declaration{Rights: c.rights})
		if r.Level != c.level {
			t.Errorf("%v: %v", c.rights, r)
		}
		if c.level == "high" && !strings.HasPrefix(r.Reason, "this script can copy what it reads to places other people can see") {
			t.Errorf("%v: %q", c.rights, r.Reason)
		}
	}
	// Spec S-30, one rule each.
	one := func(name string) []Right {
		return []Right{{Name: "drive.read", Scope: "binding"}, {Name: name, Scope: "binding"}}
	}
	for _, c := range []struct {
		d     *Declaration
		level string
	}{
		{&Declaration{Rights: one("drive.move")}, "high"},
		{&Declaration{Rights: one("drive.trash")}, "high"},
		{&Declaration{Rights: one("db.read")}, "medium"},
		{&Declaration{Rights: one("links.create")}, "medium"},
		{&Declaration{Rights: one("actions.call")}, "medium"},
		{&Declaration{Rights: one("tags.write")}, "low"},
		{&Declaration{Rights: one("drive.rename")}, "low"},
		{&Declaration{Rights: one("store")}, "low"},
		{&Declaration{Rights: one("drive.read"), Every: map[string]Schedule{"d": {Cron: "@daily"}}}, "medium"},
		{&Declaration{Rights: one("drive.read"), On: map[string]Hook{"file.created": {}}}, "medium"},
	} {
		if r := RiskOf(c.d); r.Level != c.level || r.Reason == "" {
			t.Errorf("%v: %v, want %s", c.d.Rights, r, c.level)
		}
	}
}

// Coordinator S5: scopes in words, and every high right in the risk line.
func TestScopeWordsAndRiskReasons(t *testing.T) {
	for glob, want := range map[string]string{
		"Deliverables/**":         "“Deliverables” in the folder it is attached to, and everything under it",
		"Inbox/*":                 "what is directly inside “Inbox” in the folder it is attached to",
		"*":                       "what is directly inside the folder it is attached to",
		"**":                      "everything in the folder it is attached to",
		"Out":                     "“Out” in the folder it is attached to",
		"Deliverables/Superseded": "“Superseded” in “Deliverables” in the folder it is attached to",
		"*/Inbox/*":               "what is directly inside “Inbox” in each folder directly inside the folder it is attached to",
		"Inbox/*.pdf":             "items named like “*.pdf” directly inside “Inbox” in the folder it is attached to",
		"**/Inbox":                "paths like “**/Inbox” in the folder it is attached to (a * stands for any one name, ** for any number of folders)",
	} {
		if got := ScopeWords("binding:" + glob); got != want {
			t.Errorf("%s:\n got %q\nwant %q", glob, got, want)
		}
	}
	tidy := RiskOf(&Declaration{Rights: []Right{{Name: "drive.read", Scope: "binding"}, {Name: "drive.move", Scope: "binding:Deliverables/**"},
		{Name: "drive.trash", Scope: "binding:Deliverables/**"}}, Every: map[string]Schedule{"nightly": {}}})
	if tidy.Level != "high" || !strings.Contains(tidy.Reason, "move items") || !strings.Contains(tidy.Reason, "to the trash") || !strings.Contains(tidy.Reason, "runs on its own") {
		t.Errorf("tidy's risk: %+v", tidy)
	}
}
