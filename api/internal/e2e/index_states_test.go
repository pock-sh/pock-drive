package e2e

import (
	"strings"
	"testing"
)

// POST /api/v1/index-states: what a listing polls for its rows still being
// read, instead of listing the whole folder again. It answers only for files
// the caller can read.
func TestIndexStates(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	m := e.as(member)
	mine := m.mkdir(m.root(), "Textures")
	f := m.upload(mine, "wall.png", "image/png", []byte("png"))
	folderOnly := m.mkdir(mine, "sub")
	private := h.mkdir(h.root(), "Private")
	hidden := h.upload(private, "secret.png", "image/png", []byte("png"))
	h.ok("PATCH", "/api/v1/nodes/"+private, map[string]any{"restricted": true})

	got := list(m.ok("POST", "/api/v1/index-states", map[string]any{"ids": []string{f["id"].(string), folderOnly, hidden["id"].(string)}})["items"])
	if len(got) != 1 || got[0]["id"] != f["id"] {
		t.Fatalf("index-states: %v, want only the readable file", got)
	}
	if s, _ := got[0]["index_state"].(string); s == "" {
		t.Fatalf("no index_state: %v", got[0])
	}
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = f["id"].(string)
	}
	if body := m.expect(422, "POST", "/api/v1/index-states", map[string]any{"ids": ids}); !strings.Contains(body["message"].(string), "500") {
		t.Fatalf("over the limit: %v", body)
	}
	// A read-only token may poll too.
	ro := e.anon().withToken(m.tokenFor("viewer", map[string]any{"read_only": true}))
	if n := len(list(ro.ok("POST", "/api/v1/index-states", map[string]any{"ids": []string{f["id"].(string)}})["items"])); n != 1 {
		t.Fatalf("read-only token: %d items", n)
	}
}
