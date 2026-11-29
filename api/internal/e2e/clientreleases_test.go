package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type releaseKit struct {
	t    *testing.T
	priv ed25519.PrivateKey
	kid  string
}

// sign returns the publish body for a manifest.
func (k releaseKit) body(m map[string]any) map[string]any {
	raw, _ := json.Marshal(m)
	return map[string]any{"manifest": base64.StdEncoding.EncodeToString(raw),
		"signature": map[string]any{"alg": "ed25519", "key_id": k.kid, "sig": base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, raw))}}
}

func artifact(platform, role, version, file string, data []byte) map[string]any {
	return map[string]any{"platform": platform, "role": role, "file": file, "url": "/api/client/v1/artifacts/" + version + "/" + file,
		"size": len(data), "sha256": sha(data)}
}

func manifest(channel, version string, at time.Time, arts ...map[string]any) map[string]any {
	list := []any{}
	for _, a := range arts {
		list = append(list, a)
	}
	return map[string]any{"schema": 1, "product": "pock-drive", "channel": channel, "version": version,
		"published_at": at.UTC().Format(time.RFC3339), "rollback": false, "notes": "Avengers Tower build", "artifacts": list}
}

// uploadArtifact asks for a PUT and sends the bytes.
func uploadArtifact(t *testing.T, c *client, version, file string, data []byte) {
	t.Helper()
	up := c.expect(201, "POST", "/api/v1/client-releases/artifacts", map[string]any{"version": version, "file": file, "size": len(data)})
	req, _ := http.NewRequest(up["method"].(string), up["url"].(string), bytes.NewReader(data))
	for k, v := range up["headers"].(map[string]any) {
		req.Header.Set(k, v.(string))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT artifact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT artifact: %d %s", resp.StatusCode, b)
	}
}

// TestClientReleases: signed manifests are checked (signature, shape,
// artifacts' bytes, ordering) and served byte for byte; artifacts download
// through short redirects; only admins and services given the capability
// publish; the public routes carry nothing but the release.
func TestClientReleases(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	anon := e.anon()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	k := releaseKit{t: t, priv: priv, kid: "test-2026a"}

	// Not configured yet: publishing says so; public reads are 404.
	anon.expect(404, "GET", "/api/client/v1/releases/stable.json", nil)
	anon.expect(404, "GET", "/api/client/v1/releases/nightly.json", nil)
	anon.expect(404, "GET", "/api/client/v1/download/windows-x64", nil)
	anon.expect(404, "GET", "/api/client/v1/download/beos", nil)
	h.expect(501, "POST", "/api/v1/client-releases", k.body(manifest("stable", "1.0.0", time.Now())))
	e.svc.ClientReleaseKeys = map[string]ed25519.PublicKey{k.kid: pub}

	// Who may: admins and services with the capability; not members, not
	// devices, not a service without it.
	ch.expect(403, "GET", "/api/v1/client-releases", nil)
	ch.expect(403, "POST", "/api/v1/client-releases/artifacts", map[string]any{"version": "1.0.0", "file": "a.exe", "size": 1})
	ch.expect(403, "POST", "/api/v1/client-releases", k.body(manifest("stable", "1.0.0", time.Now())))
	dev, _ := e.linkDevice(h, "Avengers Tower build box")
	dev.expect(403, "GET", "/api/v1/client-releases", nil)
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Release pipeline"})["id"].(string)
	pipeline := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "ci"})["token"].(string))
	pipeline.expect(403, "GET", "/api/v1/client-releases", nil)
	h.expect(422, "PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": map[string]any{"publish_client_releases": true}})
	h.ok("PATCH", "/api/v1/admin/users/"+sid, map[string]any{"capabilities": map[string]any{"publish_client_releases": true}})
	pipeline.ok("GET", "/api/v1/client-releases", nil)

	// Publish 1.0.0 to stable: installer + update for Windows.
	inst, upd := []byte("installer bytes 1.0.0"), []byte("update bytes 1.0.0")
	uploadArtifact(t, pipeline, "1.0.0", "PockDriveSetup-1.0.0-x64.exe", inst)
	uploadArtifact(t, pipeline, "1.0.0", "pock-drive-1.0.0-x64.exe", upd)
	t0 := time.Now().Add(-time.Hour)
	m1 := manifest("stable", "1.0.0", t0, artifact("windows-x64", "installer", "1.0.0", "PockDriveSetup-1.0.0-x64.exe", inst),
		artifact("windows-x64", "update", "1.0.0", "pock-drive-1.0.0-x64.exe", upd))
	m1["min_supported"] = "0.9.0"
	m1["driver"] = map[string]any{"name": "winfsp", "min_version": "2.0"}

	// Refusals before anything is published.
	bad := k.body(m1)
	bad["signature"].(map[string]any)["sig"] = base64.StdEncoding.EncodeToString(ed25519.Sign(otherPriv, []byte("x")))
	pipeline.expect(422, "POST", "/api/v1/client-releases", bad)
	forged := releaseKit{t: t, priv: otherPriv, kid: k.kid}
	pipeline.expect(422, "POST", "/api/v1/client-releases", forged.body(m1))
	unknownKey := releaseKit{t: t, priv: priv, kid: "someone-elses"}
	pipeline.expect(422, "POST", "/api/v1/client-releases", unknownKey.body(m1))
	extra := manifest("stable", "1.0.0", t0, artifact("windows-x64", "installer", "1.0.0", "PockDriveSetup-1.0.0-x64.exe", inst))
	extra["telemetry_url"] = "https://example.com"
	pipeline.expect(422, "POST", "/api/v1/client-releases", k.body(extra))
	lying := manifest("stable", "1.0.0", t0, artifact("windows-x64", "installer", "1.0.0", "PockDriveSetup-1.0.0-x64.exe", []byte("installer bytes 9.9.9"))) // same size, other bytes
	if code, b, _ := pipeline.do("POST", "/api/v1/client-releases", k.body(lying)); code != 422 || !strings.Contains(string(b), `"artifact_mismatch"`) {
		t.Fatalf("artifact mismatch: %d %s", code, b)
	}
	offURL := manifest("stable", "1.0.0", t0, artifact("windows-x64", "installer", "1.0.0", "PockDriveSetup-1.0.0-x64.exe", inst))
	offURL["artifacts"].([]any)[0].(map[string]any)["url"] = "https://example.com/evil.exe"
	pipeline.expect(422, "POST", "/api/v1/client-releases", k.body(offURL))
	anon.expect(404, "GET", "/api/client/v1/releases/stable.json", nil)

	rel := pipeline.expect(201, "POST", "/api/v1/client-releases", k.body(m1))
	if rel["version"] != "1.0.0" || rel["current"] != true || rel["min_supported"] != "0.9.0" {
		t.Fatalf("published: %v", rel)
	}
	// A published file can't be replaced.
	pipeline.expect(409, "POST", "/api/v1/client-releases/artifacts", map[string]any{"version": "1.0.0", "file": "PockDriveSetup-1.0.0-x64.exe", "size": 5})

	// Public: the exact signed bytes, verifiable, cacheable; no session.
	code, b, hd := anon.do("GET", "/api/client/v1/releases/stable.json", nil)
	if code != 200 || !strings.Contains(hd.Get("Cache-Control"), "public") || hd.Get("ETag") == "" {
		t.Fatalf("manifest: %d %v %s", code, hd, b)
	}
	var got struct {
		Channel   string
		Manifest  string
		Signature struct{ Alg, KeyID, Sig string } `json:"signature"`
	}
	_ = json.Unmarshal(b, &got)
	var sigWire struct {
		Signature struct {
			KeyID string `json:"key_id"`
		} `json:"signature"`
	}
	_ = json.Unmarshal(b, &sigWire)
	raw, _ := base64.StdEncoding.DecodeString(got.Manifest)
	sig, _ := base64.StdEncoding.DecodeString(got.Signature.Sig)
	want, _ := json.Marshal(m1)
	if !bytes.Equal(raw, want) || !ed25519.Verify(pub, raw, sig) || sigWire.Signature.KeyID != k.kid || got.Signature.Alg != "ed25519" {
		t.Fatalf("served manifest isn't the signed one: %s", b)
	}
	for _, leak := range []string{"harrison", "carl", "pock.example", sid, "created_by", "Release pipeline"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("public manifest carries %q: %s", leak, b)
		}
	}
	if code, _, _ := anon.do("GET", "/api/client/v1/releases/stable.json", nil); code != 200 {
		t.Fatalf("again: %d", code)
	}
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/client/v1/releases/stable.json", nil)
	req.Header.Set("If-None-Match", hd.Get("ETag"))
	if resp, err := anon.http.Do(req); err != nil || resp.StatusCode != 304 {
		t.Fatalf("conditional GET: %v %v", resp, err)
	}

	// Download: the stable installer by platform, then a short presigned URL.
	code, _, hd = anon.do("GET", "/api/client/v1/download/windows-x64", nil)
	if code != 302 || hd.Get("Location") != "/api/client/v1/artifacts/1.0.0/PockDriveSetup-1.0.0-x64.exe" {
		t.Fatalf("download: %d %v", code, hd)
	}
	anon.expect(404, "GET", "/api/client/v1/download/macos-arm64", nil)
	code, _, hd = anon.do("GET", "/api/client/v1/artifacts/1.0.0/PockDriveSetup-1.0.0-x64.exe", nil)
	if code != 302 || hd.Get("Cache-Control") != "no-store" || !strings.Contains(hd.Get("Location"), "X-Amz-Expires=300") {
		t.Fatalf("artifact: %d %v", code, hd)
	}
	resp, err := http.Get(hd.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(body, inst) {
		t.Fatalf("artifact bytes: %q", body)
	}
	anon.expect(404, "GET", "/api/client/v1/artifacts/1.0.0/not-published.exe", nil)
	anon.expect(404, "GET", "/api/client/v1/artifacts/1.0.0/..%2F..%2Fsecret", nil)

	// Ordering: same or lower version is refused, so is an older published_at.
	if code, b, _ := pipeline.do("POST", "/api/v1/client-releases", k.body(manifest("stable", "1.0.0", t0.Add(time.Minute),
		artifact("windows-x64", "installer", "1.0.0", "PockDriveSetup-1.0.0-x64.exe", inst)))); code != 409 || !strings.Contains(string(b), "release_not_newer") {
		t.Fatalf("same version: %d %s", code, b)
	}
	inst2 := []byte("installer bytes 1.1.0")
	uploadArtifact(t, pipeline, "1.1.0", "PockDriveSetup-1.1.0-x64.exe", inst2)
	a2 := artifact("windows-x64", "installer", "1.1.0", "PockDriveSetup-1.1.0-x64.exe", inst2)
	pipeline.expect(409, "POST", "/api/v1/client-releases", k.body(manifest("stable", "1.1.0", t0.Add(-time.Minute), a2)))
	r2 := pipeline.expect(201, "POST", "/api/v1/client-releases", k.body(manifest("stable", "1.1.0", t0.Add(time.Minute), a2)))
	// A signed rollback to 1.0.0 is allowed (newer published_at).
	rb := manifest("stable", "1.0.0", t0.Add(2*time.Minute), artifact("windows-x64", "installer", "1.0.0", "PockDriveSetup-1.0.0-x64.exe", inst))
	rb["rollback"] = true
	pipeline.expect(201, "POST", "/api/v1/client-releases", k.body(rb))
	// Re-pointing to an earlier release keeps history; beta is separate.
	h.expect(204, "POST", "/api/v1/client-releases/stable/current", map[string]any{"release_id": r2["id"]})
	if _, _, hd := anon.do("GET", "/api/client/v1/download/windows-x64", nil); hd.Get("Location") != "/api/client/v1/artifacts/1.1.0/PockDriveSetup-1.1.0-x64.exe" {
		t.Fatalf("after re-point: %v", hd)
	}
	h.expect(404, "POST", "/api/v1/client-releases/beta/current", map[string]any{"release_id": r2["id"]})
	ch.expect(403, "POST", "/api/v1/client-releases/stable/current", map[string]any{"release_id": rel["id"]})
	anon.expect(404, "GET", "/api/client/v1/releases/beta.json", nil)
	items := list(h.ok("GET", "/api/v1/client-releases", nil)["items"])
	if len(items) != 3 {
		t.Fatalf("history: %d", len(items))
	}
	current := 0
	for _, it := range items {
		if it["current"] == true {
			current++
			if it["id"] != r2["id"] {
				t.Fatalf("current: %v", it)
			}
		}
	}
	if current != 1 {
		t.Fatalf("%d current releases", current)
	}
}

// TestDevicePlatform: devices report a platform at link and heartbeat; the
// devices list shows it.
func TestDevicePlatform(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	app := e.anon()
	app.csrf = false
	l := app.expect(201, "POST", "/api/mount/v1/link", map[string]any{"client": "pock-drive", "machine": "Avengers Tower laptop", "app_version": "1.0.0", "platform": "Windows"})
	code := l["user_code"].(string)
	info := ch.ok("GET", "/api/v1/device-links/"+strings.ToLower(strings.ReplaceAll(code, "-", "")), nil)
	if info["platform"] != "windows" {
		t.Fatalf("link info: %v", info)
	}
	ch.ok("POST", "/api/v1/device-links/"+code+"/approve", map[string]any{})
	tok := app.ok("POST", "/api/mount/v1/link/token", map[string]any{"device_code": l["device_code"]})
	dev := ch.withToken(tok["token"].(string))
	devs := list(ch.ok("GET", "/api/v1/devices", nil)["items"])
	if len(devs) != 1 || devs[0]["platform"] != "windows" {
		t.Fatalf("devices: %v", devs)
	}
	dev.expect(204, "POST", "/api/mount/v1/heartbeat", map[string]any{"state": "mounted", "platform": "macos"})
	if devs := list(ch.ok("GET", "/api/v1/devices", nil)["items"]); devs[0]["platform"] != "macos" {
		t.Fatalf("after heartbeat: %v", devs)
	}
	dev.expect(204, "POST", "/api/mount/v1/heartbeat", map[string]any{"state": "mounted", "platform": "<script>"})
	if devs := list(ch.ok("GET", "/api/v1/devices", nil)["items"]); devs[0]["platform"] != "macos" {
		t.Fatalf("a bad platform replaced a good one: %v", devs)
	}
}
