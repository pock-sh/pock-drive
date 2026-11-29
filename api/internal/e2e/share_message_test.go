package e2e

import (
	"strings"
	"testing"
)

// A link's message: kept to safe formatting when saved, shown to whoever
// opens the link (only once it is unlocked), changed and removed by editing.
func TestShareLinkMessage(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	dir := ch.mkdir(ch.root(), "Client drop")

	msg := `<p>Hi <b>Sam</b>, the <a href="https://pock.example" onclick="x()">plans</a> go here.</p><script>alert(1)</script><img src=x onerror=alert(1)>`
	l := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "upload", "password": "hunter22", "slug": "client-drop", "message": msg})
	want := `<p>Hi <strong>Sam</strong>, the <a href="https://pock.example" target="_blank" rel="noopener noreferrer nofollow">plans</a> go here.</p>`
	if l["message"] != want {
		t.Fatalf("created message: %v", l["message"])
	}
	id := l["id"].(string)

	anon := e.anon()
	base := "/api/public/links/client-drop"
	// Locked, the message is not given away.
	if r := anon.ok("GET", base, nil); r["requires_password"] != true || r["message"] != nil {
		t.Fatalf("locked link: %v", r)
	}
	anon.expect(204, "POST", base+"/unlock", map[string]any{"password": "hunter22"})
	if r := anon.ok("GET", base, nil); r["message"] != want {
		t.Fatalf("unlocked link: %v", r)
	}

	// Edited, then cleared: an editor left with an empty paragraph is no message.
	if p := ch.ok("PATCH", "/api/v1/links/"+id, map[string]any{"message": "<div>New <i>words</i></div>"}); p["message"] != "<p>New <em>words</em></p>" {
		t.Fatalf("edited message: %v", p["message"])
	}
	if p := ch.ok("PATCH", "/api/v1/links/"+id, map[string]any{"message": "<p><br></p>"}); p["message"] != nil {
		t.Fatalf("cleared message: %v", p["message"])
	}
	if r := anon.ok("GET", base, nil); r["message"] != nil {
		t.Fatalf("cleared message still shown: %v", r)
	}
	// A change that does not name the message leaves it alone.
	ch.ok("PATCH", "/api/v1/links/"+id, map[string]any{"message": "<p>Kept</p>"})
	if p := ch.ok("PATCH", "/api/v1/links/"+id, map[string]any{"max_uses": 5}); p["message"] != "<p>Kept</p>" {
		t.Fatalf("message lost on an unrelated change: %v", p["message"])
	}

	ch.expect(422, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "upload", "message": strings.Repeat("a", 20001)})
}
