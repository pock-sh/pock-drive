package scriptapi

import (
	"encoding/json"
	"flag"
	"os"
	"regexp"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the reference in docs/guide-scripts.md")

func TestOperationTable(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range Ops {
		if seen[o.Name] {
			t.Errorf("%s: listed twice", o.Name)
		}
		seen[o.Name] = true
		if o.Sig == "" || o.Doc == "" {
			t.Errorf("%s: needs a signature and a line of documentation", o.Name)
		}
		if !strings.HasPrefix(o.Sig, o.Name+"(") {
			t.Errorf("%s: its signature %q must start with its name", o.Name, o.Sig)
		}
		switch o.Team {
		case "F0", "F1", "F2", "F3":
		default:
			t.Errorf("%s: team %q", o.Name, o.Team)
		}
		if o.Class == Local {
			if o.Right != "" || o.Cost != 0 || o.Qualifier != nil {
				t.Errorf("%s: a local operation has no right, cost or qualifier", o.Name)
			}
			continue
		}
		if o.Cost <= 0 {
			t.Errorf("%s: a host operation costs at least 1", o.Name)
		}
		if o.Right == "" && o.Name != "run.reveal" {
			t.Errorf("%s: a host operation needs a right", o.Name)
		}
		if o.Right != "" {
			r, ok := RightByName(o.Right)
			if !ok {
				t.Errorf("%s: unknown right %s", o.Name, o.Right)
			}
			if o.Qualifier != nil && r.Only == OnlyRefused {
				t.Errorf("%s: qualified, but %s takes no only-list", o.Name, o.Right)
			}
			if r.Only == OnlyRequired && o.Qualifier == nil && o.Class != Read {
				t.Errorf("%s: %s must name what it allows, but the operation gives no qualifier", o.Name, o.Right)
			}
			if o.Class == Write && !r.Write {
				t.Errorf("%s: a write operation under %s, which is not a write right", o.Name, o.Right)
			}
		}
		if o.Class == Write {
			if o.Plan.Verb == "" || o.Plan.One == "" || o.Plan.Many == "" {
				t.Errorf("%s: a write operation needs its preview words", o.Name)
			}
			if o.Preview != Planned {
				t.Errorf("%s: every write is planned in a preview", o.Name)
			}
			if _, ok := Causes[o.Name]; !ok {
				t.Errorf("%s: say in Causes which events it can cause", o.Name)
			}
		}
	}
	for name := range Causes {
		if o, ok := Find(name); !ok || o.Class != Write {
			t.Errorf("Causes lists %s, not a write operation", name)
		}
	}
	// The renamed groundwork calls are gone, with no aliases.
	for _, old := range []string{"drive.node", "drive.children", "drive.find", "drive.ensure_folder", "drive.ensure_path",
		"drive.reveal", "drive.caller_can", "db.describe", "db.run"} {
		if _, ok := Find(old); ok {
			t.Errorf("%s is still an operation", old)
		}
	}
	// Move and trash are explicit and high; nothing deletes for good.
	for _, name := range []string{"drive.move", "drive.trash"} {
		if r, _ := RightByName(name); r.Risk != "high" {
			t.Errorf("%s must be rated high", name)
		}
	}
	for _, o := range Ops {
		if strings.Contains(o.Name, "delete") && o.Name != "drive.store.delete" || strings.Contains(o.Name, "purge") ||
			strings.Contains(o.Name, "empty") || strings.Contains(o.Name, "restore") {
			t.Errorf("%s: scripts never delete for good, empty or restore the trash", o.Name)
		}
	}
}

func TestRightsTable(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Rights {
		if seen[r.Name] {
			t.Errorf("%s: listed twice", r.Name)
		}
		seen[r.Name] = true
		if !strings.Contains(r.Sentence, "{scope}") && r.Name != "store" && r.Name != "actions.call" && r.Name != WriteBeyondCaller {
			t.Errorf("%s: its sentence must say where ({scope})", r.Name)
		}
		if r.Only != OnlyRefused && r.SentenceOnly == "" {
			t.Errorf("%s: takes an only-list, so it needs SentenceOnly", r.Name)
		}
		if roleRank[r.Role] == 0 {
			t.Errorf("%s: role %q", r.Name, r.Role)
		}
		switch r.Risk {
		case "low", "medium", "high":
		default:
			t.Errorf("%s: risk %q", r.Name, r.Risk)
		}
	}
}

func TestQualifiers(t *testing.T) {
	args := func(vs ...any) []json.RawMessage {
		var out []json.RawMessage
		for _, v := range vs {
			b, _ := json.Marshal(v)
			out = append(out, b)
		}
		return out
	}
	for _, c := range []struct {
		op   string
		args []json.RawMessage
		want string
		bad  bool
	}{
		{"drive.tags.add", args([]string{"a"}, []string{"doc.kind:drawing", "x"}), "doc.kind:drawing x", false},
		{"drive.tags.add", args([]string{"a"}), "", true},
		{"drive.links.create", args("id", map[string]any{"mode": "upload"}), "upload", false},
		{"drive.links.create", args("id", map[string]any{}), "", true},
		{"drive.db.run", args("id", "seed_project", map[string]any{}), "seed_project", false},
		{"drive.db.run", args("id"), "", true},
		{"drive.events.emit", args("files_requested", "id", map[string]any{}), "files_requested", false},
		{"drive.actions.call", args("scripts/a.lua", "go", map[string]any{}), "scripts/a.lua#go", false},
	} {
		o, _ := Find(c.op)
		got, err := o.Qualifier(c.args)
		if (err != nil) != c.bad || strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v %v, want %q (error %v)", c.op, got, err, c.want, c.bad)
		}
	}
}

func TestAllows(t *testing.T) {
	tags, _ := RightByName("tags.write")
	links, _ := RightByName("links.create")
	db, _ := RightByName("db.run")
	for _, c := range []struct {
		r     Right
		only  []string
		value string
		want  bool
	}{
		{tags, nil, "anything", true},
		{tags, []string{"doc.kind"}, "doc.kind", true},
		{tags, []string{"doc.kind"}, "doc.kind:drawing", true},
		{tags, []string{"doc.kind"}, "doc.kind.sub", true},
		{tags, []string{"doc.kind"}, "doc.kinds", false},
		{tags, []string{"doc.kind"}, "doc", false},
		{links, nil, "upload", true},
		{links, []string{"view"}, "upload", false},
		{db, nil, "seed", false}, // required: an empty list allows nothing
		{db, []string{"seed"}, "seed", true},
		{db, []string{"seed"}, "seed_more", false},
	} {
		if got := c.r.Allows(c.only, c.value); got != c.want {
			t.Errorf("%s %v allows %q: %v, want %v", c.r.Name, c.only, c.value, got, c.want)
		}
	}
}

func TestPlanSentence(t *testing.T) {
	for _, c := range []struct {
		counts map[string]int
		want   string
	}{
		{nil, "This will change nothing."},
		{map[string]int{"drive.folders.ensure": 6, "drive.db.create": 1}, "This will create 6 folders and a database."},
		{map[string]int{"drive.folders.create": 1, "drive.folders.ensure_path": 2}, "This will create 3 folders."},
		{map[string]int{"drive.folders.create": 1, "drive.nodes.move": 2, "drive.tags.add": 1}, "This will move 2 items, create a folder and tag an item."},
		// Coordinator S4: the trash is its own phrase, untagging reads as
		// words, one event takes "an".
		{map[string]int{"drive.nodes.move": 2, "drive.nodes.trash": 1, "drive.tags.remove": 3, "drive.events.emit": 1},
			"This will move 2 items, move an item to the trash, remove tags from 3 items and announce an event."},
		{map[string]int{"drive.links.create": 1, "drive.store.set": 2}, "This will create a share link and remember 2 values."},
	} {
		if got := PlanSentence(c.counts); got != c.want {
			t.Errorf("%v: %q, want %q", c.counts, got, c.want)
		}
	}
}

func TestRoleFor(t *testing.T) {
	for _, c := range []struct {
		rights []string
		want   string
	}{
		{nil, ""},
		{[]string{"drive.read", "store"}, "viewer"},
		{[]string{"drive.read", "drive.create"}, "editor"},
		// Review A, High: no right gives the identity a manager's grant;
		// links.create's share right is lifted for its own call alone
		// (core.Actor.LinkShare).
		{[]string{"drive.read", "links.create", "drive.trash"}, "editor"},
	} {
		if got := RoleFor(c.rights); got != c.want {
			t.Errorf("%v: %q, want %q", c.rights, got, c.want)
		}
	}
	for _, r := range Rights {
		if r.Role == "manager" {
			t.Errorf("%s gives a script's identity a manager's grant", r.Name)
		}
	}
}

const guide = "../../../docs/guide-scripts.md"

// TestScriptReferenceIsCurrent: the public guide's reference is the
// table's (go test ./internal/scriptapi -run TestScriptReferenceIsCurrent
// -update rewrites it).
func TestScriptReferenceIsCurrent(t *testing.T) {
	b, err := os.ReadFile(guide)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	const begin, end = "<!-- ops:begin -->\n", "<!-- ops:end -->"
	i, j := strings.Index(doc, begin), strings.Index(doc, end)
	if i < 0 || j < i {
		t.Fatalf("%s: no %q … %q markers", guide, strings.TrimSpace(begin), end)
	}
	want := doc[:i+len(begin)] + Reference() + doc[j:]
	if want == doc {
		return
	}
	if *update {
		if err := os.WriteFile(guide, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Errorf("%s: the reference is stale; run go test ./internal/scriptapi -run TestScriptReferenceIsCurrent -update", guide)
}

// The public reference names no sandbox internals.
func TestReferenceSaysNothingOfTheSandbox(t *testing.T) {
	ref := strings.ToLower(Reference())
	for _, w := range []string{"landlock", "seccomp", "rlimit", "worker", "sandbox", "pipe"} {
		if strings.Contains(ref, w) {
			t.Errorf("the reference mentions %q", w)
		}
	}
}

// Coordinator S4: every sentence the table can make, for one item and for
// several, is printed (go test -v) and reads as English: no "a upload",
// no "1 item and 1 item", no raw glob or id.
func TestEveryPlanSentence(t *testing.T) {
	bad := regexp.MustCompile(`(?i)\ba [aeiou]|\ban [^aeiou\s]|\b1 [a-z]+s\b|[*?\[]|binding:|[0-9a-f]{8}-[0-9a-f]{4}-`)
	all := map[string]int{}
	for _, o := range Ops {
		if o.Plan.Verb == "" {
			continue
		}
		all[o.Name] = 2
		for _, n := range []int{1, 3} {
			s := PlanSentence(map[string]int{o.Name: n})
			t.Logf("%s ×%d: %s", o.Name, n, s)
			if bad.MatchString(s) || !strings.HasPrefix(s, "This will ") || !strings.HasSuffix(s, ".") {
				t.Errorf("%s ×%d: %q", o.Name, n, s)
			}
		}
	}
	s := PlanSentence(all)
	t.Logf("everything ×2: %s", s)
	if bad.MatchString(s) || strings.Contains(s, "item and") {
		t.Errorf("everything: %q", s)
	}
	if s := PlanSentence(map[string]int{"drive.nodes.move": 1, "drive.nodes.trash": 1}); s != "This will move an item and move an item to the trash." {
		t.Errorf("move and trash: %q", s)
	}
}
