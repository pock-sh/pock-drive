package e2e

import (
	"strings"
	"testing"
)

// GET /api/v1/me tells the caller its own capabilities (user.capabilities:
// names and booleans, every one): a service can confirm what an admin
// granted it, from any of its tokens. Nothing about any other account is in
// the answer.
func TestMeCapabilities(t *testing.T) {
	f := mfSetup(t)
	me := func(c *client) (map[string]any, map[string]any) {
		t.Helper()
		m := c.ok("GET", "/api/v1/me", nil)
		u, _ := m["user"].(map[string]any)
		caps, _ := u["capabilities"].(map[string]any)
		if u == nil || caps == nil {
			t.Fatalf("/me without user or capabilities: %v", m)
		}
		for k, v := range caps {
			if _, ok := v.(bool); !ok {
				t.Fatalf("capability %s is %T, want a boolean", k, v)
			}
		}
		for k := range m {
			if k != "user" && k != "root_id" && k != "brand" {
				t.Fatalf("/me has %q", k)
			}
		}
		return u, caps
	}
	for name, c := range map[string]*client{"service": f.owner, "service, folder-limited token": f.ownerIn} {
		u, caps := me(c)
		if u["kind"] != "service" || u["name"] != "Library service" {
			t.Fatalf("%s: user %v", name, u)
		}
		want := map[string]bool{"api_access": true, "managed_folders": true, "mount": true, "public_links": false, "upload_links": false,
			"webhooks": false, "manage_transforms": false, "access_check": false, "manage_databases": false, "publish_client_releases": false}
		for k, v := range want {
			if caps[k] != v {
				t.Fatalf("%s: %s = %v, want %v (%v)", name, k, caps[k], v, caps)
			}
		}
	}
	// A grant the admin makes later shows at once.
	f.h.ok("PATCH", "/api/v1/admin/services/"+f.ownerID, map[string]any{"capabilities": map[string]any{"manage_databases": true}})
	if _, caps := me(f.ownerIn); caps["manage_databases"] != true {
		t.Fatalf("after the grant: %v", caps)
	}
	// A person sees their own, and only theirs.
	u, caps := me(f.ch)
	if u["id"] != f.ch.user["id"] || caps["public_links"] != true || caps["managed_folders"] != false {
		t.Fatalf("person: %v %v", u["id"], caps)
	}
	_, gcaps := me(f.guest)
	if gcaps["public_links"] != false || gcaps["api_access"] != false {
		t.Fatalf("guest: %v", gcaps)
	}
	if _, raw, _ := f.owner.do("GET", "/api/v1/me", nil); strings.Contains(string(raw), "Other service") || strings.Contains(string(raw), f.ch.user["id"].(string)) {
		t.Fatalf("/me names another account: %s", raw)
	}
}

// A service claims a managed folder with a token limited to a folder:
// inside the token's root it may (the capability is the service's, the
// reach is the token's); outside it, the folder is not there for it.
func TestManagedFoldersClaimFolderLimited(t *testing.T) {
	f := mfSetup(t)
	claim := map[string]any{"managed_tree": true}
	inside := f.owner.mkdir(f.lib, "Claimed by a limited token")
	if n := f.ownerIn.ok("PATCH", "/api/v1/nodes/"+inside, claim); n["managed_tree"].(map[string]any)["root"] != true {
		t.Fatalf("claim inside the token's root: %v", n["managed_tree"])
	}
	// A token limited to Staging: Library's other folders are outside it.
	staging := f.e.anon().withToken(f.serviceToken(map[string]any{"name": "staging only", "root_node_id": f.stage}))
	outside := f.owner.mkdir(f.lib, "Outside the token")
	staging.errOf(404, "not_found", "PATCH", "/api/v1/nodes/"+outside, claim)
	if n := f.owner.ok("GET", "/api/v1/nodes/"+outside, nil)["node"].(map[string]any); n["managed_tree"] != nil {
		if mt := n["managed_tree"].(map[string]any); mt["root"] == true {
			t.Fatalf("the refused claim took: %v", mt)
		}
	}
	// And inside Staging it may.
	in := f.owner.mkdir(f.stage, "Inside staging")
	staging.ok("PATCH", "/api/v1/nodes/"+in, claim)
}
