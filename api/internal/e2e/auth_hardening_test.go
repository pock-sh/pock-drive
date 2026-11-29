package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/auth"
)

// ---- a software WebAuthn authenticator (ES256, "none" attestation) ----

type softKey struct {
	t      *testing.T
	priv   *ecdsa.PrivateKey
	credID []byte
}

func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &softKey{t: t, priv: priv, credID: id}
}

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func cborHead(major byte, n uint64) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 256:
		return []byte{major<<5 | 24, byte(n)}
	default:
		return []byte{major<<5 | 25, byte(n >> 8), byte(n)}
	}
}

func cborInt(i int64) []byte {
	if i < 0 {
		return cborHead(1, uint64(-1-i))
	}
	return cborHead(0, uint64(i))
}
func cborBytes(b []byte) []byte { return append(cborHead(2, uint64(len(b))), b...) }
func cborText(s string) []byte  { return append(cborHead(3, uint64(len(s))), s...) }
func cborMap(kv ...[]byte) []byte {
	out := cborHead(5, uint64(len(kv)/2))
	for _, p := range kv {
		out = append(out, p...)
	}
	return out
}

func (k *softKey) coseKey() []byte {
	pub, err := k.priv.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		k.t.Fatal(err)
	}
	return cborMap(cborInt(1), cborInt(2), cborInt(3), cborInt(-7), cborInt(-1), cborInt(1),
		cborInt(-2), cborBytes(pub[1:33]), cborInt(-3), cborBytes(pub[33:65]))
}

func authData(rpID string, flags byte, count uint32, attested []byte) []byte {
	h := sha256.Sum256([]byte(rpID))
	out := append([]byte{}, h[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, count)
	return append(out, attested...)
}

// attestation is a "none" attestationObject for this key.
func (k *softKey) attestation(rpID string, flags byte) []byte {
	att := make([]byte, 16) // AAGUID
	att = binary.BigEndian.AppendUint16(att, uint16(len(k.credID)))
	att = append(att, k.credID...)
	att = append(att, k.coseKey()...)
	return cborMap(cborText("fmt"), cborText("none"), cborText("attStmt"), cborMap(),
		cborText("authData"), cborBytes(authData(rpID, flags|0x40, 0, att)))
}

func clientData(typ, challenge, origin string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin, "crossOrigin": false})
	return b
}

// assert signs authenticatorData || SHA-256(clientDataJSON).
func (k *softKey) assert(rpID string, flags byte, count uint32, cd []byte) (ad, sig []byte) {
	ad = authData(rpID, flags, count, nil)
	h := sha256.Sum256(cd)
	dig := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, dig[:])
	if err != nil {
		k.t.Fatal(err)
	}
	return ad, sig
}

const (
	flagUP = 0x01
	flagUV = 0x04
)

// registerPasskey runs registration as c; tweak changes what the
// authenticator reports. It returns the finish status and body.
func registerPasskey(c *client, k *softKey, origin string, tweak func(rpID *string, flags *byte, typ *string, origin *string)) (int, []byte) {
	c.e.t.Helper()
	begin := c.ok("POST", "/api/v1/auth/passkeys/register/begin", nil)
	rpID := begin["rp"].(map[string]any)["id"].(string)
	flags, typ := byte(flagUP|flagUV), "webauthn.create"
	if tweak != nil {
		tweak(&rpID, &flags, &typ, &origin)
	}
	code, b, _ := c.do("POST", "/api/v1/auth/passkeys/register/finish", map[string]any{
		"label":                  "test key",
		"cred_id_b64":            b64u(k.credID),
		"client_data_b64":        b64u(clientData(typ, begin["challenge"].(string), origin)),
		"attestation_object_b64": b64u(k.attestation(rpID, flags)),
	})
	return code, b
}

type assertion struct {
	rpID, typ, origin, challenge string
	flags                        byte
	count                        uint32
	signer                       *softKey
}

func loginPasskey(c *client, k *softKey, origin string, count uint32, tweak func(*assertion)) (int, map[string]any) {
	c.e.t.Helper()
	begin := c.ok("POST", "/api/v1/auth/passkeys/login/begin", nil)
	as := &assertion{rpID: begin["rpId"].(string), typ: "webauthn.get", origin: origin, challenge: begin["challenge"].(string),
		flags: flagUP | flagUV, count: count, signer: k}
	if tweak != nil {
		tweak(as)
	}
	cd := clientData(as.typ, as.challenge, as.origin)
	ad, sig := as.signer.assert(as.rpID, as.flags, as.count, cd)
	code, b, _ := c.do("POST", "/api/v1/auth/passkeys/login/finish", map[string]any{
		"cred_id_b64": b64u(k.credID), "client_data_b64": b64u(cd), "auth_data_b64": b64u(ad), "signature_b64": b64u(sig)})
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	out["body"] = string(b)
	return code, out
}

// Passkey registration and sign-in are real WebAuthn ceremonies: challenge,
// origin, type, rpIdHash, user presence, signature and counter are all
// checked; the key comes from the attestation, and sign-in gives the same
// session and expiring token a password sign-in does.
func TestPasskeyCeremoniesAreVerified(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	origin := e.ts.URL
	key := newSoftKey(t)

	// Registration refuses what a real browser on this drive would not send.
	for name, tw := range map[string]func(*string, *byte, *string, *string){
		"another origin":   func(_ *string, _ *byte, _ *string, o *string) { *o = "https://evil.example" },
		"another rp id":    func(rp *string, _ *byte, _ *string, _ *string) { *rp = "evil.example" },
		"no user presence": func(_ *string, f *byte, _ *string, _ *string) { *f = 0 },
		"wrong type":       func(_ *string, _ *byte, typ *string, _ *string) { *typ = "webauthn.get" },
	} {
		if code, b := registerPasskey(ch, key, origin, tw); code < 400 || code >= 500 {
			t.Fatalf("register with %s: got %d %s, want a 4xx", name, code, b)
		}
	}
	// A narrowed API token can't add a way to sign in.
	apiTok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "script"})["token"].(string)
	ch.withToken(apiTok).expect(403, "POST", "/api/v1/auth/passkeys/register/begin", nil)

	if code, b := registerPasskey(ch, key, origin, nil); code != 201 {
		t.Fatalf("register: %d %s", code, b)
	}
	if got := list(ch.ok("GET", "/api/v1/auth/passkeys", nil)["items"]); len(got) != 1 || got[0]["cred_id_b64"] != b64u(key.credID) {
		t.Fatalf("passkeys: %v", got)
	}

	anon := e.anon()
	other := newSoftKey(t)
	for name, c := range map[string]struct {
		tw   func(*assertion)
		want int
	}{
		"another origin":   {func(a *assertion) { a.origin = "https://evil.example" }, 403},
		"another rp id":    {func(a *assertion) { a.rpID = "evil.example" }, 403},
		"no user presence": {func(a *assertion) { a.flags = flagUV }, 403},
		"wrong type":       {func(a *assertion) { a.typ = "webauthn.create" }, 422},
		"unknown challenge": {func(a *assertion) {
			a.challenge = b64u([]byte("0123456789abcdef0123456789abcdef"))
		}, 401},
		"another key's signature": {func(a *assertion) { a.signer = other }, 401},
	} {
		if code, out := loginPasskey(anon, key, origin, 1, c.tw); code != c.want {
			t.Fatalf("sign-in with %s: got %d %v, want %d", name, code, out["body"], c.want)
		}
	}

	code, out := loginPasskey(anon, key, origin, 5, nil)
	if code != 200 || out["token"] == nil {
		t.Fatalf("sign-in: %d %v", code, out["body"])
	}
	tok := out["token"].(string)
	anon.ok("GET", "/api/v1/me", nil) // the session cookie
	ch.withToken(tok).ok("GET", "/api/v1/me", nil)
	var exp *time.Time
	var kind string
	if err := e.pool.QueryRow(e.ctx, `SELECT expires_at, kind FROM api_tokens WHERE prefix = $1`, tok[:10]).Scan(&exp, &kind); err != nil {
		t.Fatal(err)
	}
	if exp == nil || kind != "session" || exp.After(time.Now().Add(e.srv.Cfg.SessionLifetime+time.Minute)) {
		t.Fatalf("sign-in token: kind %s, expires %v; want a session token living the session lifetime", kind, exp)
	}

	// The counter must go up: a replayed or cloned authenticator is refused.
	if code, out := loginPasskey(e.anon(), key, origin, 5, nil); code != 401 {
		t.Fatalf("same counter again: %d %v", code, out["body"])
	}

	// A disabled account can't sign in with its passkey, and its live
	// session and token stop working.
	h := e.as(admin)
	h.ok("POST", "/api/v1/admin/users/"+ch.user["id"].(string)+"/disabled", map[string]any{"disabled": true})
	ch.expect(401, "GET", "/api/v1/me", nil)
	anon.expect(401, "GET", "/api/v1/me", nil)
	ch.withToken(tok).expect(401, "GET", "/api/v1/me", nil)
	if code, out := loginPasskey(e.anon(), key, origin, 6, nil); code != 403 {
		t.Fatalf("disabled account's passkey: %d %v", code, out["body"])
	}
	h.ok("POST", "/api/v1/admin/users/"+ch.user["id"].(string)+"/disabled", map[string]any{"disabled": false})
	if code, out := loginPasskey(e.anon(), key, origin, 7, nil); code != 200 {
		t.Fatalf("enabled again: %d %v", code, out["body"])
	}
}

// The admin user routes work on PostgreSQL, answer 404 for unknown ids, and
// a delete is all or nothing.
func TestAdminDisableAndDeleteUser(t *testing.T) {
	e := setup(t, "")
	h, br := e.as(admin), e.as(member2)
	nobody := uuid.NewString()
	h.expect(404, "POST", "/api/v1/admin/users/"+nobody+"/disabled", map[string]any{"disabled": true})
	h.expect(404, "DELETE", "/api/v1/admin/users/"+nobody, nil)
	br.expect(403, "POST", "/api/v1/admin/users/"+h.user["id"].(string)+"/disabled", map[string]any{"disabled": true})

	// Disabling ends the sessions; enabling doesn't bring them back.
	h.ok("POST", "/api/v1/admin/users/"+br.user["id"].(string)+"/disabled", map[string]any{"disabled": true})
	br.expect(401, "GET", "/api/v1/me", nil)
	var sessions int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM sessions WHERE user_id = $1`, br.user["id"]).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("sessions after disable: %d %v", sessions, err)
	}
	h.ok("POST", "/api/v1/admin/users/"+br.user["id"].(string)+"/disabled", map[string]any{"disabled": false})
	br = e.as(member2)
	tok := br.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "keep"})["token"].(string)

	// Someone with recorded activity can't be hard-deleted, and the failed
	// delete leaves their tokens and sessions alone.
	h.expect(409, "DELETE", "/api/v1/admin/users/"+br.user["id"].(string), nil)
	br.ok("GET", "/api/v1/me", nil)
	br.withToken(tok).ok("GET", "/api/v1/me", nil)

	// An account with nothing on the drive goes, with its credentials.
	hash, _ := auth.HashPassword("a-long-password")
	fresh, err := e.svc.UpsertLocalUser(e.ctx, "fresh", "fresh@pock.example", "Fresh", "member", hash)
	if err != nil {
		t.Fatal(err)
	}
	h.expect(204, "DELETE", "/api/v1/admin/users/"+fresh.ID.String(), nil)
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM users WHERE id = $1`, fresh.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("deleted user still there: %d %v", n, err)
	}
}

// Vault routes check the caller's access to the folder: read to see a
// vault's salt and check value, manage to set or remove them.
func TestVaultFoldersNeedFolderAccess(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := h.root()
	vault := func(id string) string { return "/api/v1/nodes/" + id + "/vault" }
	mine := map[string]any{"salt_b64": "c2FsdC1vbmU", "verify_token_b64": "dG9rZW4tb25l"}
	theirs := map[string]any{"salt_b64": "ZXZpbA", "verify_token_b64": "ZXZpbA"}

	private := ch.mkdir(root, "Private vault")
	ch.ok("PATCH", "/api/v1/nodes/"+private, map[string]any{"restricted": true})
	ch.expect(201, "POST", vault(private), mine)

	// Someone who can't open the folder can't see, replace or remove it.
	br.expect(404, "GET", vault(private), nil)
	br.expect(404, "POST", vault(private), theirs)
	br.expect(404, "DELETE", vault(private), nil)
	if got := ch.ok("GET", vault(private), nil); got["salt_b64"] != "c2FsdC1vbmU" || got["enabled"] != true {
		t.Fatalf("vault after another person's attempts: %v", got)
	}

	// A contributor can read a shared vault but not change it.
	team := ch.mkdir(root, "Team vault")
	ch.expect(201, "POST", vault(team), mine)
	if got := br.ok("GET", vault(team), nil); got["enabled"] != true {
		t.Fatalf("contributor reading the team vault: %v", got)
	}
	br.expect(403, "POST", vault(team), theirs)
	br.expect(403, "DELETE", vault(team), nil)

	// The list shows only vaults the caller can read.
	var ids []string
	for _, v := range list(br.ok("GET", "/api/v1/vaults", nil)["items"]) {
		ids = append(ids, v["folder_id"].(string))
	}
	if !contains(ids, team) || contains(ids, private) {
		t.Fatalf("vaults listed to another member: %v", ids)
	}
	if got := list(ch.ok("GET", "/api/v1/vaults", nil)["items"]); len(got) != 2 {
		t.Fatalf("owner's vaults: %v", got)
	}

	br.expect(404, "GET", vault("not-a-folder-id"), nil)
	file := ch.upload(team, "a.txt", "text/plain", []byte("x"))["id"].(string)
	ch.expect(422, "POST", vault(file), mine)
	ch.expect(204, "DELETE", vault(private), nil)
	if got := ch.ok("GET", vault(private), nil); got["enabled"] != false {
		t.Fatalf("vault after delete: %v", got)
	}
}

// Password sign-in stops guessing: past a handful of failures an account is
// refused for a while, the right password included, and a name with no
// account behaves the same. The token issue_token hands out expires.
func TestPasswordSignInThrottlesGuessing(t *testing.T) {
	e := setup(t, "")
	hash, _ := auth.HashPassword("dana-correct-horse")
	if _, err := e.svc.UpsertLocalUser(e.ctx, "dana", "dana@pock.example", "Dana", "member", hash); err != nil {
		t.Fatal(err)
	}
	// A fixture person (the dev access fixture decides who may use the drive).
	br := e.as(member2)
	e.as(admin).expect(204, "POST", "/api/v1/admin/users/"+br.user["id"].(string)+"/password", map[string]any{"password": "erin-correct-horse"})
	c := e.anon()
	login := func(id, pw string) map[string]any {
		return map[string]any{"identifier": id, "password": pw, "issue_token": true}
	}
	for _, id := range []string{"dana", "nobody-here"} {
		for range 10 {
			c.expect(401, "POST", "/auth/login", login(id, "wrong-password"))
		}
		c.expect(429, "POST", "/auth/login", login(id, "wrong-password"))
		c.expect(429, "POST", "/auth/login", login(id, id+"-correct-horse"))
	}

	out := c.ok("POST", "/auth/login", login(member2, "erin-correct-horse"))
	tok, _ := out["token"].(string)
	if tok == "" || out["token_expires_at"] == nil {
		t.Fatalf("issue_token: %v", out)
	}
	var exp *time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT expires_at FROM api_tokens WHERE prefix = $1`, tok[:10]).Scan(&exp); err != nil {
		t.Fatal(err)
	}
	if exp == nil || exp.After(time.Now().Add(e.srv.Cfg.SessionLifetime+time.Minute)) {
		t.Fatalf("sign-in token expires %v; want the session lifetime", exp)
	}
	c.withToken(tok).ok("GET", "/api/v1/me", nil)
}

// The desktop mount token is never more than the credential that asks for
// it: a folder-limited token mints a folder-limited one that expires with
// it, and someone who may not mount gets none.
func TestDesktopMountTokenIsNoWiderThanItsCaller(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	inside, outside := ch.mkdir(root, "Mounted"), ch.mkdir(root, "Elsewhere")
	until := time.Now().Add(10 * time.Minute).UTC().Truncate(time.Second)
	narrow := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "narrow", "root_node_id": inside, "expires_at": until})["token"].(string)

	mt := ch.withToken(narrow).expect(201, "POST", "/api/v1/mount/token", map[string]any{"label": "Desktop"})["token"].(string)
	m := ch.withToken(mt)
	m.ok("GET", "/api/v1/nodes/"+inside, nil)
	m.expect(404, "GET", "/api/v1/nodes/"+outside, nil)
	var exp *time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT expires_at FROM api_tokens WHERE prefix = $1`, mt[:10]).Scan(&exp); err != nil {
		t.Fatal(err)
	}
	if exp == nil || exp.After(until.Add(time.Second)) {
		t.Fatalf("mount token expires %v, after its caller's %v", exp, until)
	}

	if out := ch.expect(201, "POST", "/api/v1/mount/token", nil); out["expires_at"] == nil {
		t.Fatalf("mount token from a session: %v", out)
	}
	h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": map[string]any{
		"public_links": true, "upload_links": true, "api_access": true, "webhooks": true, "mount": false}})
	ch.expect(403, "POST", "/api/v1/mount/token", nil)
}
