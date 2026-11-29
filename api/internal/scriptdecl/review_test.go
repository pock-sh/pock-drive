package scriptdecl

import (
	"encoding/json"
	"strings"
	"testing"
)

// Third review M-2: the approval screen's sentence is true of the rights
// it is shown for.
func TestTrust(t *testing.T) {
	r := func(names ...string) []Right {
		var out []Right
		for _, n := range names {
			out = append(out, Right{Name: n, Scope: "binding"})
		}
		return out
	}
	const read, create, run = "drive.read", "drive.create", "db.run"
	for _, c := range []struct {
		rights []Right
		want   string
	}{
		{r(read), RunsSeen},
		{r(read, create), RunsSeen + " " + WriteGuarantee},
		{r(read, run), RunsSeen + " " + WriteGuarantee},
		{r(read, "drive.trash"), RunsSeen + " " + WriteGuarantee},
		{r(read, create, WriteBeyondCaller), RunsSeen + " " + WriteBeyondTrust},
		{r(read, ReadBeyondCaller), RunsSeen + " " + ReadBeyondTrust},
		{r(read, create, ReadBeyondCaller), RunsSeen + " " + ReadBeyondWriteTrust},
		{r(read, create, ReadBeyondCaller, WriteBeyondCaller), RunsSeen + " " + ReadBeyondWriteTrust + " " + WriteBeyondTrust},
		{r(read, "store"), RunsSeen + " " + WriteGuarantee + " " + StoreTrust},
	} {
		if got := Trust(&Declaration{Rights: c.rights}); got != c.want {
			t.Errorf("%v:\n got %q\nwant %q", c.rights, got, c.want)
		}
	}
	d := &Declaration{Rights: r(read), Every: map[string]Schedule{"daily": {Cron: "@daily"}},
		Events: &Events{Namespace: "tower", Emits: map[string]Emit{"done": {Webhook: true}, "quiet": {}}}}
	if got, want := Trust(d), RunsSeen+" "+AutomationTrust+" Announces script.tower.done to webhooks outside the drive."; got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}

	// Review B: the automation sentence holds with several bindings and
	// says who steers a hook (share-link holders included) and with whose
	// rights; "when someone runs it" is said only of a script with actions,
	// and a hook's writes get their own sentence; paths in rights are
	// matched at each call (review A).
	for _, want := range []string{"each run acts only as itself through one folder", "share link", "need not be signed in", "how often", "its own rights, not theirs"} {
		if !strings.Contains(AutomationTrust, want) {
			t.Errorf("AutomationTrust lacks %q: %s", want, AutomationTrust)
		}
	}
	hookOnly := &Declaration{Rights: r(read, create), On: map[string]Hook{"file.created": {}}}
	if got := Trust(hookOnly); strings.Contains(got, WriteGuarantee) || !strings.Contains(got, AutomationWriteTrust) {
		t.Errorf("a hook with a write right and no actions: %s", got)
	}
	both := &Declaration{Rights: r(read, create), On: map[string]Hook{"file.created": {}}, Actions: map[string]Action{"go": {Label: "Go"}}}
	if got := Trust(both); !strings.Contains(got, WriteGuarantee) || !strings.Contains(got, AutomationWriteTrust) {
		t.Errorf("actions and a hook with a write right: %s", got)
	}
	if got := Trust(&Declaration{Rights: r(read, "drive.trash")}); strings.Contains(got, AutomationWriteTrust) || strings.Contains(got, GlobScopeTrust) {
		t.Errorf("no hooks, no globs: %s", got)
	}
	// Coordinator S1: declared refusals are delivered unless the script
	// reads beyond the person, and approval says which.
	refusing := map[string]Action{"go": {Label: "Go", Refusals: map[string]Refusal{"needs_postcode": {Message: "Add the postcode."}}}}
	if got := Trust(&Declaration{Rights: r(read, create), Actions: refusing}); !strings.Contains(got, RefusalsTrust+" “Add the postcode.”.") || strings.Contains(got, RefusalsWithheldTrust) {
		t.Errorf("refusals, no read-beyond: %s", got)
	}
	if got := Trust(&Declaration{Rights: r(read, ReadBeyondCaller), Actions: refusing}); !strings.Contains(got, RefusalsWithheldTrust) || strings.Contains(got, RefusalsTrust) {
		t.Errorf("refusals, read-beyond: %s", got)
	}
	glob := &Declaration{Rights: []Right{{Name: read, Scope: "binding"}, {Name: "drive.trash", Scope: "binding:*/Inbox/*"}}}
	if got := Trust(glob); !strings.Contains(got, GlobScopeTrust) || !strings.Contains(GlobScopeTrust, "when each call is made") {
		t.Errorf("a right with a path: %s", got)
	}
}

// Spec S-04: narrowing is not growth; adding only-values or dropping the
// only-list is.
func TestCompareOnly(t *testing.T) {
	prev := &Declaration{Rights: []Right{
		{Name: "tags.write", Scope: "binding", Only: []string{"doc.kind", "doc.stage"}},
		{Name: "db.run", Scope: "binding", Only: []string{"add"}},
		{Name: "links.create", Scope: "binding", Only: []string{"view"}},
		{Name: "drive.read", Scope: "binding"},
		{Name: "drive.trash", Scope: "binding"},
	}}
	next := &Declaration{Rights: []Right{
		{Name: "tags.write", Scope: "binding", Only: []string{"doc.kind"}},
		{Name: "db.run", Scope: "binding", Only: []string{"add", "statement:remove"}},
		{Name: "links.create", Scope: "binding"},
		{Name: "drive.read", Scope: "binding"},
		{Name: "drive.move", Scope: "binding"},
	}}
	ch := Compare(prev, next)
	got, _ := json.Marshal(map[string]any{"added": ch.AddedRights, "widened": ch.WidenedRights, "narrowed": ch.NarrowedRights,
		"removed": ch.RemovedRights, "unchanged": ch.UnchangedRights})
	want := `{"added":[{"right":"drive.move","scope":"binding"}],` +
		`"narrowed":[{"right":"tags.write","scope":"binding","only":["doc.kind"]}],` +
		`"removed":[{"right":"drive.trash","scope":"binding"}],` +
		`"unchanged":[{"right":"drive.read","scope":"binding"}],` +
		`"widened":[{"right":"db.run","scope":"binding","added":["statement:remove"]},{"right":"links.create","scope":"binding","added":[],"unrestricted":true}]}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if g := ch.Grows(); len(g) != 3 || g[0].Name != "drive.move" || g[1].Only[0] != "statement:remove" || g[2].Name != "links.create" {
		t.Fatalf("grows %v", g)
	}
	// The same only-list in another order is unchanged.
	a := Right{Name: "db.run", Scope: "binding", Only: []string{"a", "b"}}
	b := Right{Name: "db.run", Scope: "binding", Only: []string{"b", "a"}}
	if !a.Equal(b) || a.Equal(Right{Name: "db.run", Scope: "binding", Only: []string{"a"}}) {
		t.Fatal("Equal")
	}
}

func TestBinderNeeds(t *testing.T) {
	for _, c := range []struct {
		right string
		only  []string
		want  string
	}{
		{"drive.read", nil, `[{"kind":"can","value":"read"}]`},
		{"drive.trash", nil, `[{"kind":"can","value":"delete"}]`},
		{"drive.move", nil, `[{"kind":"can","value":"write"},{"kind":"can","value":"upload"}]`},
		{"db.create", nil, `[{"kind":"can","value":"upload"},{"kind":"databases","value":"on"}]`},
		{"tags.write", nil, `[{"kind":"can","value":"write"},{"kind":"tag","value":""}]`},
		{"tags.write", []string{"doc.kind"}, `[{"kind":"can","value":"write"},{"kind":"tag","value":"doc.kind"}]`},
		{"links.create", []string{"upload"}, `[{"kind":"can","value":"share"},{"kind":"capability","value":"upload_links"}]`},
		{"links.create", nil, `[{"kind":"can","value":"share"},{"kind":"capability","value":"public_links"},{"kind":"capability","value":"upload_links"}]`},
		{"actions.call", []string{"s.lua#a"}, `[{"kind":"action","value":"s.lua#a"}]`},
		{"store", nil, `null`},
	} {
		got, _ := json.Marshal(BinderNeeds(c.right, c.only))
		if string(got) != c.want {
			t.Errorf("%s %v: %s, want %s", c.right, c.only, got, c.want)
		}
	}
}

// The approval screen's who-sentence names both folders the gate checks
// and the admins exclusion (third review M-2: the page renders this).
func TestWhoSentence(t *testing.T) {
	for _, c := range []struct {
		rule Rule
		want string
	}{
		{Rule{MinRole: "editor"}, "Who can run this: people who are at least editor both on the folder where they use it and on the folder it is attached to."},
		{Rule{Principals: []string{"a"}}, "Who can run this: 1 named person. Admins cannot run this unless they are named."},
		{Rule{}, "Nobody can run this."},
	} {
		if got := WhoSentence(c.rule, "run"); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.rule, got, c.want)
		}
	}
}

// Fourth review L: the gate admits exactly what WhoSentence says: a folder
// alternative on both folders, the same one; a group or a name once.
func TestAdmitsBoth(t *testing.T) {
	viewer := Person{ID: "u", Rank: rankOf["viewer"], Can: map[string]bool{"read": true}}
	writer := Person{ID: "u", Rank: rankOf["viewer"], Can: map[string]bool{"read": true, "write": true}}
	editor := Person{ID: "u", Rank: rankOf["editor"], Can: map[string]bool{"read": true, "write": true}}
	none := Person{ID: "u", Can: map[string]bool{}}
	grouped := Person{ID: "u", Groups: []string{"g"}, Can: map[string]bool{}}
	mixed := Rule{MinRole: "editor", Can: "write"}
	for _, c := range []struct {
		name        string
		rule        Rule
		here, bound Person
		want        bool
	}{
		{"role on both", mixed, editor, editor, true},
		{"can on both", mixed, writer, editor, true},
		{"role here, neither there", mixed, editor, viewer, false},
		{"can here only", mixed, writer, viewer, false},
		{"role here, can there (mixed)", Rule{MinRole: "editor", Can: "upload"}, editor, Person{ID: "u", Rank: rankOf["viewer"], Can: map[string]bool{"upload": true}}, false},
		{"can here, role there (mixed)", Rule{MinRole: "editor", Can: "upload"}, Person{ID: "u", Rank: rankOf["viewer"], Can: map[string]bool{"upload": true}}, editor, false},
		{"group, no role on the bound folder", Rule{MinRole: "editor", Groups: []string{"g"}}, grouped, none, true},
		{"named", Rule{Principals: []string{"u"}}, none, none, true},
	} {
		if got := c.rule.AdmitsBoth(c.here, c.bound); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
