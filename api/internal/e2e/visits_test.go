package e2e

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func visitList(t *testing.T, c *client, query string) (items []map[string]any, raw map[string]any) {
	t.Helper()
	got := c.ok("GET", "/api/v1/me/visits"+query, nil)
	return list(got["items"]), got
}

func visitNames(items []map[string]any) string {
	var names []string
	for _, x := range items {
		names = append(names, x["name"].(string))
	}
	return strings.Join(names, ",")
}

func storedVisits(t *testing.T, e *env, user any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM recent_visits WHERE user_id = $1::uuid`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The history fills once from the person's own web activity, lists only what
// they can open now, is theirs alone, and is never an existence oracle.
func TestVisitsPrivateAndFiltered(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	tower := ch.mkdir(root, "Avengers Tower")
	models := ch.mkdir(tower, "Models")
	plan := ch.upload(tower, "level-30-plan.txt", "text/plain", []byte("plan"))["id"].(string)

	// Before first use: one web listing (seeded) and one through a token (not).
	ch.ok("GET", "/api/v1/nodes/"+tower+"/children", nil)
	tok := e.anon().withToken(ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string))
	tok.ok("GET", "/api/v1/nodes/"+models+"/children", nil)
	items, _ := visitList(t, ch, "")
	if visitNames(items) != "Avengers Tower" {
		t.Fatalf("seeded from web activity only: %q", visitNames(items))
	}

	// Tokens can't read or write it.
	tok.expect(403, "GET", "/api/v1/me/visits", nil)
	tok.expect(403, "POST", "/api/v1/me/visits", map[string]any{"node_id": models})
	tok.expect(403, "DELETE", "/api/v1/me/visits", nil)

	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": models})
	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": plan})
	items, _ = visitList(t, ch, "")
	if visitNames(items) != "level-30-plan.txt,Models,Avengers Tower" {
		t.Fatalf("newest first: %q", visitNames(items))
	}
	if p := pathNames(items[1]); p != "Drive/Avengers Tower" {
		t.Fatalf("path: %q", p)
	}
	if items, _ = visitList(t, ch, "?kind=folder&limit=1"); visitNames(items) != "Models" {
		t.Fatalf("kind and limit: %q", visitNames(items))
	}
	ch.expect(422, "GET", "/api/v1/me/visits?kind=pictures", nil)
	ch.expect(422, "GET", "/api/v1/me/visits?limit=101", nil)

	// Private: someone else sees only their own (nothing), admins included.
	if items, _ = visitList(t, br, ""); len(items) != 0 {
		t.Fatalf("another person's history: %q", visitNames(items))
	}
	if items, _ = visitList(t, h, ""); len(items) != 0 {
		t.Fatalf("an admin read someone's history: %q", visitNames(items))
	}

	// Not an oracle: unreadable and unknown ids answer 204 and store nothing.
	secret := ch.mkdir(root, "Vault")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	before := storedVisits(t, e, br.user["id"])
	br.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": secret})
	br.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": uuid.NewString()})
	br.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": root})
	if storedVisits(t, e, br.user["id"]) != before {
		t.Fatal("stored a visit to something unreadable, unknown or the root")
	}
	// An admin's override open isn't recorded either.
	h.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": secret})
	if storedVisits(t, e, h.user["id"]) != 0 {
		t.Fatal("recorded an admin override open")
	}

	// Access lost: left out, never named; trash likewise, back on restore.
	shared := ch.mkdir(root, "Avengers Tower Shared")
	br.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": shared})
	ch.ok("PATCH", "/api/v1/nodes/"+shared, map[string]any{"restricted": true})
	if _, raw := visitList(t, br, ""); strings.Contains(string(mustJSON(raw)), "Avengers Tower Shared") {
		t.Fatalf("a lost item is named: %v", raw)
	}
	ch.expect(204, "DELETE", "/api/v1/nodes/"+models, nil)
	if items, _ = visitList(t, ch, "?kind=folder"); visitNames(items) != "Avengers Tower" {
		t.Fatalf("trashed listed: %q", visitNames(items))
	}
	ch.ok("POST", "/api/v1/nodes/"+models+"/restore", nil)
	if items, _ = visitList(t, ch, "?kind=folder"); visitNames(items) != "Models,Avengers Tower" {
		t.Fatalf("restored missing: %q", visitNames(items))
	}

	// Remove one, clear all; clearing doesn't bring the seeded past back.
	ch.expect(204, "DELETE", "/api/v1/me/visits?node_id="+plan, nil)
	if items, _ = visitList(t, ch, ""); visitNames(items) != "Models,Avengers Tower" {
		t.Fatalf("after removing one: %q", visitNames(items))
	}
	ch.expect(204, "DELETE", "/api/v1/me/visits", nil)
	if items, _ = visitList(t, ch, ""); len(items) != 0 {
		t.Fatalf("after clearing: %q", visitNames(items))
	}

	// Paused: nothing is recorded until it is resumed.
	ch.expect(204, "PUT", "/api/v1/me/visits/pause", nil)
	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": models})
	if items, raw := visitList(t, ch, ""); len(items) != 0 || raw["paused"] != true {
		t.Fatalf("paused but recorded: %v", raw)
	}
	ch.expect(204, "DELETE", "/api/v1/me/visits/pause", nil)
	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": models})
	if items, raw := visitList(t, ch, ""); len(items) != 1 || raw["paused"] != false {
		t.Fatalf("resumed but not recorded: %v", raw)
	}
}

// Opens within 30 minutes are one visit; frecency halves each week; the
// history keeps the 200 best by frecency.
func TestVisitsFrecencyAndPrune(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	keeper := ch.mkdir(root, "Avengers Tower")
	uid := ch.user["id"]
	row := func(id string) (visits int, frecency float64) {
		t.Helper()
		for _, x := range list(ch.ok("GET", "/api/v1/me/visits?limit=100", nil)["items"]) {
			if x["id"] == id {
				return int(x["visits"].(float64)), x["frecency"].(float64)
			}
		}
		t.Fatalf("%s not in history", id)
		return
	}

	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": keeper})
	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": keeper})
	if v, f := row(keeper); v != 1 || math.Abs(f-1) > 0.01 {
		t.Fatalf("one open: visits=%d frecency=%v", v, f)
	}
	// A week later with a score of 2: it reads as 1, and a new open adds 1.
	if _, err := e.pool.Exec(e.ctx, `UPDATE recent_visits SET score = 2, scored_at = now() - interval '7 days',
		visited_at = now() - interval '7 days' WHERE user_id = $1::uuid`, uid); err != nil {
		t.Fatal(err)
	}
	if _, f := row(keeper); math.Abs(f-1) > 0.01 {
		t.Fatalf("decayed frecency: %v", f)
	}
	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": keeper})
	if v, f := row(keeper); v != 2 || math.Abs(f-2) > 0.01 {
		t.Fatalf("second visit: visits=%d frecency=%v", v, f)
	}
	u, err := e.srv.S.UserByID(e.ctx, uuid.MustParse(uid.(string)))
	if err != nil {
		t.Fatal(err)
	}
	fr, err := e.srv.S.Frecency(e.ctx, core.Actor{User: u, Channel: "web"}, []uuid.UUID{uuid.MustParse(keeper), uuid.New()})
	if err != nil || len(fr) != 1 || math.Abs(fr[uuid.MustParse(keeper)]-2) > 0.01 {
		t.Fatalf("Frecency: %v %v", fr, err)
	}

	// Make it the best item, then open 200 more: the 200 best stay, it among them.
	if _, err := e.pool.Exec(e.ctx, `UPDATE recent_visits SET score = 50, visited_at = now() - interval '2 days' WHERE user_id = $1::uuid`, uid); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": ch.mkdir(root, "F"+strconv.Itoa(i))})
	}
	if n := storedVisits(t, e, uid); n != 200 {
		t.Fatalf("kept %d rows", n)
	}
	var kept bool
	if err := e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM recent_visits WHERE user_id = $1::uuid AND node_id = $2::uuid)`, uid, keeper).Scan(&kept); err != nil || !kept {
		t.Fatalf("pruned the best item (err %v)", err)
	}
}

// A folder in the history shows the same picture of what's inside as in its
// parent's listing (it was a blank tile before).
func TestVisitsFolderPreview(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	tower := ch.mkdir(ch.root(), "Avengers Tower")
	png := ch.upload(tower, "lobby.png", "image/png", []byte("png"))
	vid := png["current_version"].(map[string]any)["id"].(string)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1::uuid, 'thumbnail', 'derived/'||$1::text||'/t.webp', 'image/webp', 1)`, vid); err != nil {
		t.Fatal(err)
	}
	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": tower})
	items, _ := visitList(t, ch, "?kind=folder")
	if len(items) != 1 {
		t.Fatalf("visits: %s", visitNames(items))
	}
	prev := list(items[0]["preview"])
	if len(prev) != 1 || prev[0]["id"] != png["id"] || prev[0]["version_id"] != vid {
		t.Fatalf("folder preview in the history: %v", items[0]["preview"])
	}
}
