package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/pgvector/pgvector-go"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// The name-vs-content evaluation (docs/search.md, "Names above contents"):
// a small fixed set where a folder or file NAME is what the person typed and
// other files mention the same words in their text AND by meaning. Before
// name tiers, reciprocal-rank fusion put any file found by keywords and
// meaning (2/61) above a folder found by its name alone (1/61), so the
// folder sank. All data is fictional.

// nameEvalTopics: the stub embedder puts a query on the axis of the first
// topic word it holds; content chunks sit near their topic's axis (cos 0.85).
var nameEvalTopics = []struct {
	words []string
	axis  int
}{
	{[]string{"avengrs", "avengers"}, 0},
	{[]string{"fifth", "890"}, 1},
	{[]string{"baxter"}, 2},
	{[]string{"mjolnir", "cafe"}, 3},
	{[]string{"floor atlas"}, 4},
	{[]string{"floor plate", "level 30"}, 5},
	{[]string{"fire"}, 6},
}

func nameEvalAxis(text string) int {
	lt := strings.ToLower(text)
	for _, tp := range nameEvalTopics {
		for _, w := range tp.words {
			if strings.Contains(lt, w) {
				return tp.axis
			}
		}
	}
	return 9
}

func nameEvalStub() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		data := []map[string]any{}
		for i, s := range in.Input {
			v := unitVec(map[int]float32{nameEvalAxis(s): 1})
			data = append(data, map[string]any{"index": i, "embedding": v.Slice()})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
}

type nameEvalFixture struct {
	e                                      *env
	ch                                     *client
	tower, drawings, atlas, fifth, archive string
	ids                                    map[string]string // name → id
}

// buildNameEval makes the fixture tree:
//
//	/Projects/Avengers Tower/                project.manifest.json, README.md (text + meaning)
//	    Drawings/floor-atlas.pdf             (name only: a scan with no text layer)
//	    Drawings/level-30-plan.pdf           text "Level 30 gross floor plate …"
//	    Notes/coordination-notes.md, index.md  text mentioning "floor atlas"
//	/Archive/Avengers Tower (2024)/old-brief.md
//	/Projects/890 Fifth Avenue/site-notes.md   + /Reference/fifth-avenue-survey.md
//	/Projects/baxter-building-refurb/scope.md  + /Reference/baxter-notes.md
//	/Projects/Café Mjölnir/menu-board.md       + /Reference/cafe-mjolnir-fitout.md
//	/Reports/Fire Engineering Report L3.pdf
func buildNameEval(t *testing.T, e *env) *nameEvalFixture {
	ch := e.as(member)
	root := ch.root()
	f := &nameEvalFixture{e: e, ch: ch, ids: map[string]string{}}
	near := func(axis, salt int) *pgvector.Vector {
		v := unitVec(map[int]float32{axis: 0.85, 20 + salt: 0.527})
		return &v
	}
	salt := 0
	file := func(parent, name, text string) string {
		id := ch.upload(parent, name, "text/plain", []byte("x"))["id"].(string)
		if text != "" {
			salt++
			e.chunk(id, 0, text, map[string]any{"char": 0}, near(nameEvalAxis(text+" "+name), salt))
		}
		f.ids[name] = id
		return id
	}
	dir := func(parent, name string) string {
		id := ch.mkdir(parent, name)
		f.ids[name] = id
		return id
	}
	projects, archive, reference, reports := dir(root, "Projects"), dir(root, "Archive"), dir(root, "Reference"), dir(root, "Reports")
	f.archive = archive
	f.tower = dir(projects, "Avengers Tower")
	file(f.tower, "project.manifest.json", "Avengers Tower project manifest. Avengers Tower is a 32-storey tower; Avengers Tower levels 1-32.")
	file(f.tower, "README.md", "# Avengers Tower\nOverview of the Avengers Tower model and its drawings.")
	f.drawings = dir(f.tower, "Drawings")
	f.atlas = file(f.drawings, "floor-atlas.pdf", "")
	file(f.drawings, "level-30-plan.pdf", "Level 30 gross floor plate 1,074 m2, core and lift lobby.")
	notes := dir(f.tower, "Notes")
	file(notes, "coordination-notes.md", "The floor atlas is issued; check the floor atlas before coordination.")
	file(notes, "index.md", "Index: floor atlas, sections, elevations.")
	file(dir(archive, "Avengers Tower (2024)"), "old-brief.md", "Avengers Tower brief 2024 for the Avengers Tower competition.")
	f.fifth = dir(projects, "890 Fifth Avenue")
	file(f.fifth, "site-notes.md", "Site notes for 890 Fifth Avenue: deliveries from Fifth Avenue, 890 Fifth Avenue loading dock.")
	file(reference, "fifth-avenue-survey.md", "Survey of 890 Fifth Avenue frontage.")
	file(dir(projects, "baxter-building-refurb"), "scope.md", "Baxter Building refurb scope of works for the Baxter Building refurb.")
	file(reference, "baxter-notes.md", "Baxter Building refurb meeting notes.")
	file(dir(projects, "Café Mjölnir"), "menu-board.md", "Cafe Mjolnir menu board signage for Cafe Mjolnir.")
	file(reference, "cafe-mjolnir-fitout.md", "Cafe Mjolnir fit-out notes.")
	file(reports, "Fire Engineering Report L3.pdf", "Fire engineering report: fire safety requirements, egress widths and fire separation.")
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)
	return f
}

type nameEvalCase struct {
	q, want, kind string // the first hit: name and kind
	content       bool   // a content question: no folder may come in the top 3
}

var nameEvalCases = []nameEvalCase{
	{q: "Avengers Tower", want: "Avengers Tower", kind: "folder"},
	{q: "avengers tower", want: "Avengers Tower", kind: "folder"},
	{q: "AVENGERS-TOWER", want: "Avengers Tower", kind: "folder"},
	{q: "avengers", want: "Avengers Tower", kind: "folder"},
	{q: "avengrs towr", want: "Avengers Tower", kind: "folder"},
	{q: "890 fifth", want: "890 Fifth Avenue", kind: "folder"},
	{q: "fifth avenue 890", want: "890 Fifth Avenue", kind: "folder"},
	{q: "baxter building refurb", want: "baxter-building-refurb", kind: "folder"},
	{q: "cafe mjolnir", want: "Café Mjölnir", kind: "folder"},
	{q: "floor atlas", want: "floor-atlas.pdf", kind: "file"},
	{q: "gross floor plate on level 30", want: "level-30-plan.pdf", kind: "file", content: true},
	{q: "fire safety requirements", want: "Fire Engineering Report L3.pdf", kind: "file", content: true},
}

// runNameEval runs every case and returns how many put the answer first,
// the MRR@10 and a line per case.
func runNameEval(t *testing.T, f *nameEvalFixture) (first int, mrr float64, lines []string) {
	t.Helper()
	for _, c := range nameEvalCases {
		res := f.ch.ok("GET", "/api/v1/search?q="+url.QueryEscape(c.q), nil)
		items := list(res["items"])
		rank := 0
		folderTop3 := false
		for i, it := range items {
			n := it["node"].(map[string]any)
			if rank == 0 && i < 10 && n["name"] == c.want && n["kind"] == c.kind {
				rank = i + 1
			}
			if i < 3 && n["kind"] == "folder" {
				folderTop3 = true
			}
		}
		ok := rank == 1 && !(c.content && folderTop3)
		if ok {
			first++
		}
		if rank > 0 {
			mrr += 1 / float64(rank)
		}
		top := ""
		if len(items) > 0 {
			top = items[0]["node"].(map[string]any)["name"].(string)
		}
		lines = append(lines, fmt.Sprintf("%-32q rank %2d  first: %q", c.q, rank, top))
	}
	return first, mrr / float64(len(nameEvalCases)), lines
}

// TestSearchNamesEval: with name tiers every case puts its answer first;
// with them off (the fusion order search had before), the folder and file
// names sink under files that mention them.
func TestSearchNamesEval(t *testing.T) {
	stub := nameEvalStub()
	defer stub.Close()
	e := setup(t, stub.URL)
	f := buildNameEval(t, e)

	tiersOff := core.DefaultSearchTuning
	tiersOff.NoNameTiers = true
	e.svc.Tuning = &tiersOff
	offFirst, offMRR, offLines := runNameEval(t, f)
	e.svc.Tuning = nil
	onFirst, onMRR, onLines := runNameEval(t, f)

	t.Logf("name tiers off: %d/%d first, MRR@10 %.3f\n  %s", offFirst, len(nameEvalCases), offMRR, strings.Join(offLines, "\n  "))
	t.Logf("name tiers on:  %d/%d first, MRR@10 %.3f\n  %s", onFirst, len(nameEvalCases), onMRR, strings.Join(onLines, "\n  "))
	if onFirst != len(nameEvalCases) {
		t.Fatalf("name tiers: %d/%d first\n  %s", onFirst, len(nameEvalCases), strings.Join(onLines, "\n  "))
	}
	// The set must measure something: without tiers most cases fail.
	if offFirst > len(nameEvalCases)/2 {
		t.Fatalf("without tiers %d/%d already first: the set no longer shows the problem", offFirst, len(nameEvalCases))
	}
}
