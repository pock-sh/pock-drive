package scriptdecl

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// Every sentence the approval screen can show, rendered once for each
// right, scope kind and only-list, plus the trust sentences, the who
// sentences and the risk reasons. `go test -run TestApprovalSentences -v`
// prints them all, to be read as an approver would; the test fails on a
// doubled word ("attached to to the trash"), an unfilled placeholder or a
// sentence that doesn't end like one.
func approvalSentences() []string {
	var out []string
	scopes := []string{"binding", "binding:Team/*", "node:0b5e5c1e-0000-4000-8000-000000000001"}
	onlys := map[string][]string{
		"tags.write":   {"doc.kind", "project.phase"},
		"links.create": {"view", "download"},
		"db.run":       {"add_row", "statement:close_week"},
		"events.emit":  {"files_requested"},
		"actions.call": {"pock-projects:scripts/request_files.lua#request", "scripts/x.lua#go"},
	}
	for _, r := range scriptapi.Rights {
		for _, sc := range scopes {
			if r.BindingOnly && sc != "binding" {
				continue
			}
			out = append(out, Sentence(Right{Name: r.Name, Scope: sc}))
			if o := onlys[r.Name]; o != nil {
				out = append(out, Sentence(Right{Name: r.Name, Scope: sc, Only: o[:1]}))
				out = append(out, Sentence(Right{Name: r.Name, Scope: sc, Only: o}))
			}
		}
	}
	d := &Declaration{Rights: []Right{{Name: "drive.create", Scope: "binding"}, {Name: "store", Scope: "binding"}},
		On:     map[string]Hook{"file.created": {}},
		Events: &Events{Namespace: "project", Emits: map[string]Emit{"files_requested": {Webhook: true}}}}
	out = append(out, Trust(d))
	for _, rs := range [][]Right{
		{{Name: "drive.read", Scope: "binding"}},
		{{Name: ReadBeyondCaller, Scope: "binding"}},
		{{Name: ReadBeyondCaller, Scope: "binding"}, {Name: "drive.create", Scope: "binding"}},
		{{Name: WriteBeyondCaller, Scope: "binding"}, {Name: "drive.create", Scope: "binding"}},
	} {
		out = append(out, Trust(&Declaration{Rights: rs}))
	}
	// Every combination the trust sentences depend on (review B: print
	// every sentence the system can produce, for every combination).
	seen := map[string]bool{}
	for mask := 0; mask < 1<<9; mask++ {
		bit := func(i int) bool { return mask&(1<<i) != 0 }
		d := &Declaration{Rights: []Right{{Name: "drive.read", Scope: "binding"}}}
		add := func(name, scope string, only ...string) {
			d.Rights = append(d.Rights, Right{Name: name, Scope: scope, Only: only})
		}
		if bit(0) {
			add(ReadBeyondCaller, "binding")
		}
		if bit(1) {
			add(WriteBeyondCaller, "binding")
		}
		if bit(2) {
			add("drive.create", "binding")
		}
		if bit(3) {
			add("actions.call", "binding", "scripts/x.lua#go")
		}
		if bit(4) {
			d.On = map[string]Hook{"file.created": {}}
		}
		if bit(5) {
			d.Actions = map[string]Action{"go": {Label: "Go"}}
		}
		if bit(6) {
			d.Events = &Events{Namespace: "project", Emits: map[string]Emit{"files_requested": {Webhook: true}}}
		}
		if bit(7) {
			add("store", "binding")
		}
		if bit(8) {
			add("drive.move", "binding:Team/*")
		}
		if s := Trust(d); !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, r := range []Rule{{}, {Admins: true}, {MinRole: "editor"}, {Can: "write"}, {Groups: []string{"a"}},
		{Principals: []string{"a", "b"}}, {MinRole: "viewer", Admins: true, Groups: []string{"a", "b"}}} {
		out = append(out, WhoSentence(r, "run"), WhoSentence(r, "see"))
	}
	for _, rs := range [][]Right{
		{{Name: "drive.read", Scope: "node:x"}}, {{Name: "drive.move", Scope: "binding"}}, {{Name: "drive.trash", Scope: "binding"}},
		{{Name: ReadBeyondCaller, Scope: "binding"}, {Name: "drive.create", Scope: "binding"}}, {{Name: "db.read", Scope: "binding"}},
		{{Name: "links.create", Scope: "binding"}}, {{Name: "actions.call", Scope: "binding", Only: []string{"a#b"}}},
		{{Name: ReadBeyondCaller, Scope: "binding"}}, {{Name: "drive.create", Scope: "binding"}},
	} {
		r := RiskOf(&Declaration{Rights: rs})
		out = append(out, fmt.Sprintf("Risk %s: %s.", r.Level, r.Reason))
	}
	r := RiskOf(&Declaration{Rights: []Right{{Name: "drive.create", Scope: "binding"}}, On: map[string]Hook{"file.created": {}}})
	out = append(out, fmt.Sprintf("Risk %s: %s.", r.Level, r.Reason))
	r = RiskOf(&Declaration{Rights: []Right{{Name: WriteBeyondCaller, Scope: "binding"}}, Every: map[string]Schedule{"x": {}}})
	out = append(out, fmt.Sprintf("Risk %s: %s.", r.Level, r.Reason))
	return out
}

func TestApprovalSentences(t *testing.T) {
	for _, s := range approvalSentences() {
		t.Log(s)
		words := strings.Fields(strings.NewReplacer(",", "", ".", "", ";", "", ":", "", "(", "", ")", "").Replace(s))
		for i := 1; i < len(words); i++ {
			if strings.EqualFold(words[i], words[i-1]) {
				t.Errorf("doubled %q: %s", words[i], s)
			}
		}
		if strings.ContainsAny(s, "{}") {
			t.Errorf("a placeholder left: %s", s)
		}
		if s == "" || strings.ToUpper(s[:1]) != s[:1] {
			t.Errorf("not a sentence: %q", s)
		}
	}
}
