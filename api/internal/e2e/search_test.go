package e2e

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// drive_readable is a faster form of drive_access_rank(...) >= 1 over a set;
// it must agree with it for every node and every kind of person.
func TestReadableMatchesRank(t *testing.T) {
	e := setup(t, "")
	h, ch, br, guest := e.as(admin), e.as(member), e.as(member2), e.as(contractor)
	root := ch.root()
	open := ch.mkdir(root, "Open")
	ch.upload(open, "a.txt", "text/plain", []byte("a"))
	secret := ch.mkdir(open, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	ch.upload(secret, "s.txt", "text/plain", []byte("s"))
	inner := ch.mkdir(secret, "Inner")
	granted := ch.upload(inner, "for-ben.txt", "text/plain", []byte("b"))["id"].(string)
	ch.ok("POST", "/api/v1/nodes/"+granted+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	lockedFile := ch.upload(open, "locked.txt", "text/plain", []byte("l"))["id"].(string)
	ch.ok("PATCH", "/api/v1/nodes/"+lockedFile, map[string]any{"restricted": true})
	nested := ch.mkdir(inner, "Nested restricted")
	ch.ok("PATCH", "/api/v1/nodes/"+nested, map[string]any{"restricted": true})
	ch.upload(nested, "deep.txt", "text/plain", []byte("d"))
	grp := h.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Site team"})
	h.expect(204, "POST", "/api/v1/admin/groups/"+grp["id"].(string)+"/members", map[string]any{"user_id": guest.user["id"]})
	site := ch.mkdir(open, "Site")
	ch.ok("POST", "/api/v1/nodes/"+site+"/grants", map[string]any{"principal_type": "group", "principal_id": grp["id"], "role": "contributor"})
	ch.upload(site, "photo.jpg", "image/jpeg", []byte("p"))

	for _, c := range []*client{h, ch, br, guest} {
		u := c.user
		var want, got []string
		rows, err := e.pool.Query(e.ctx, `SELECT id::text FROM nodes WHERE drive_access_rank($1, $2, $3, id) >= 1 ORDER BY id`,
			u["id"], u["is_staff"], u["base_role"] == "admin")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			want = append(want, id)
		}
		rows.Close()
		rows, err = e.pool.Query(e.ctx, `SELECT x::text FROM drive_readable($1, $2, $3, ARRAY(SELECT id FROM nodes)) x ORDER BY 1`,
			u["id"], u["is_staff"], u["base_role"] == "admin")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			got = append(got, id)
		}
		rows.Close()
		if !slices.Equal(want, got) || len(want) == 0 {
			t.Fatalf("%s: drive_readable %v, rank says %v", u["email"], got, want)
		}
	}
}

func hitNames(res map[string]any) []string {
	var out []string
	for _, x := range list(res["items"]) {
		out = append(out, x["node"].(map[string]any)["name"].(string))
	}
	return out
}

func TestSearchFilters(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	p := ch.mkdir(root, "Project Alpha")
	ch.upload(p, "Site plan.pdf", "application/pdf", []byte("%PDF"))
	ch.upload(p, "plan_view.dwg", "application/octet-stream", []byte("dwg"))
	ch.upload(p, "Planting photo.jpg", "image/jpeg", []byte("jpg"))
	ch.upload(p, "100% complete.txt", "text/plain", []byte("x"))
	br.upload(root, "Ben plan.pdf", "application/pdf", []byte("%PDF"))
	secret := ch.mkdir(root, "Secret plans")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	ch.upload(secret, "Merger plan.pdf", "application/pdf", []byte("%PDF"))

	search := func(c *client, query string) []string {
		return hitNames(c.ok("GET", "/api/v1/search?"+query, nil))
	}
	// Quick: filenames only, best first; a restricted area stays hidden.
	if got := search(br, "quick=1&q=plan"); !contains(got, "Site plan.pdf") || contains(got, "Merger plan.pdf") || contains(got, "Secret plans") {
		t.Fatalf("quick: %v", got)
	}
	// Every word must match, in any order.
	if got := search(ch, "quick=1&q="+url.QueryEscape("plan site")); len(got) != 1 || got[0] != "Site plan.pdf" {
		t.Fatalf("words: %v", got)
	}
	// LIKE wildcards in the query are literal.
	if got := search(ch, "quick=1&q="+url.QueryEscape("100%")); len(got) != 1 {
		t.Fatalf("escaped %%: %v", got)
	}
	if got := search(ch, "quick=1&q=_"); len(got) != 1 || got[0] != "plan_view.dwg" {
		t.Fatalf("escaped _: %v", got)
	}
	// Type by MIME or by extension (the .dwg came up as octet-stream).
	if got := search(ch, "q=plan&type=drawing"); len(got) != 1 || got[0] != "plan_view.dwg" {
		t.Fatalf("drawing: %v", got)
	}
	if got := search(ch, "q=plan&type=pdf,image"); contains(got, "plan_view.dwg") || !contains(got, "Planting photo.jpg") || !contains(got, "Merger plan.pdf") {
		t.Fatalf("pdf+image: %v", got)
	}
	// Filters alone browse, newest first.
	if got := search(ch, "type=pdf"); len(got) != 3 || got[0] != "Merger plan.pdf" {
		t.Fatalf("browse pdf: %v", got)
	}
	if got := search(ch, "type=pdf&owner=me"); contains(got, "Ben plan.pdf") || len(got) != 2 {
		t.Fatalf("owner: %v", got)
	}
	if got := search(ch, "type=folder&folder_id="+root); !contains(got, "Project Alpha") || contains(got, "Site plan.pdf") {
		t.Fatalf("folders: %v", got)
	}
	if got := search(ch, "folder_id="+p); len(got) != 4 || got[0] != "100% complete.txt" {
		t.Fatalf("folder alone: %v", got)
	}
	tomorrow := time.Now().Add(24 * time.Hour).Format(time.DateOnly)
	if got := search(ch, "q=plan&modified_after="+tomorrow); len(got) != 0 {
		t.Fatalf("modified_after: %v", got)
	}
	if got := search(ch, "q=plan&modified_before="+tomorrow); len(got) == 0 {
		t.Fatal("modified_before found nothing")
	}
	// Hits say where they are, unless that folder is closed to the caller.
	res := ch.ok("GET", "/api/v1/search?quick=1&q="+url.QueryEscape("site plan"), nil)
	if loc := list(res["items"])[0]["location"].(map[string]any); loc["name"] != "Project Alpha" {
		t.Fatalf("location: %v", loc)
	}
	ch.expect(422, "GET", "/api/v1/search?type=spreadsheets", nil)
	ch.expect(422, "GET", "/api/v1/search", nil)
	ch.expect(422, "GET", "/api/v1/search?q=x&modified_after=yesterday", nil)
	if !strings.Contains(string(mustBody(ch, "/api/v1/search?type=nope")), "drawing") {
		t.Fatal("the error should list the valid types")
	}
}

func mustBody(c *client, path string) []byte {
	_, b, _ := c.do("GET", path, nil)
	return b
}

// A token rooted at one folder can't search another by naming it: the
// folder is not found, with words or without.
func TestSearchScopeFolder(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	a := ch.mkdir(root, "Scope A")
	b := ch.mkdir(root, "Scope B")
	ch.upload(a, "inside report.txt", "text/plain", []byte("inside"))
	ch.upload(b, "outside report.txt", "text/plain", []byte("outside"))
	tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "a only", "root_node_id": a})["token"].(string)
	sc := ch.withToken(tok)
	for _, q := range []string{"?q=report&folder_id=" + b, "?folder_id=" + b} {
		sc.errOf(404, "not_found", "GET", "/api/v1/search"+q, nil)
	}
	// Its own root and folders below it still work.
	if got := hitNames(sc.ok("GET", "/api/v1/search?folder_id="+a, nil)); len(got) != 1 || got[0] != "inside report.txt" {
		t.Fatalf("own root: %v", got)
	}
	if got := hitNames(sc.ok("GET", "/api/v1/search?q=report", nil)); len(got) != 1 || got[0] != "inside report.txt" {
		t.Fatalf("scoped words: %v", got)
	}
}
