package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// TestUploadChecksumAtComplete: a SHA-256 sent at complete is checked
// against the stored bytes for a single PUT (a mismatch publishes nothing),
// recorded as a claim for multipart (never trusted as sha256 until checked),
// and only verified or server-computed sums count as "present".
func TestUploadChecksumAtComplete(t *testing.T) {
	e := setup(t, "")
	owner := e.as(member)
	tower := owner.mkdir(owner.root(), "Avengers Tower")
	data := []byte("arc reactor schematics")

	start := func(name string, size int) map[string]any {
		return owner.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": tower, "name": name, "size": size, "mime": "application/octet-stream"})
	}

	// Single: the right sum is verified and becomes the version's sha256.
	tk := start("good.bin", len(data))
	putParts(t, tk, data)
	f := owner.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"sha256": strings.ToUpper(sha(data))})
	cv := f["current_version"].(map[string]any)
	if cv["checksum_state"] != "verified" || cv["sha256"] != sha(data) {
		t.Fatalf("verified: %v", cv)
	}

	// Single: a wrong sum is 422 and nothing is published.
	tk = start("bad.bin", len(data))
	putParts(t, tk, data)
	wrong := sha([]byte("something else"))
	code, b, _ := owner.do("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"sha256": wrong})
	if code != 422 || !strings.Contains(string(b), `"error":"checksum_mismatch"`) || !strings.Contains(string(b), `"stored_sha256":"`+sha(data)+`"`) {
		t.Fatalf("mismatch: %d %s", code, b)
	}
	for _, n := range list(owner.ok("GET", "/api/v1/nodes/"+tower+"/children", nil)["items"]) {
		if n["name"] == "bad.bin" {
			t.Fatalf("a mismatched upload was published: %v", n)
		}
	}
	// Completed anyway without a sum, it is published as a mismatch, never
	// as verified, and its sha256 is not the claim.
	f = owner.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
	cv = f["current_version"].(map[string]any)
	if cv["checksum_state"] != "mismatch" || cv["sha256"] == wrong {
		t.Fatalf("completed after a mismatch: %v", cv)
	}
	// Malformed sums are refused before anything is read.
	tk = start("odd.bin", len(data))
	putParts(t, tk, data)
	owner.expect(422, "POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"sha256": "abc"})

	// Multipart: recorded as a claim; the claim is not the version's sha256
	// and the pre-check doesn't take it as evidence.
	big := randomBytes(33 << 20)
	tk = start("big.bin", len(big))
	if tk["method"] != "multipart" {
		t.Fatalf("expected multipart: %v", tk["method"])
	}
	parts := putParts(t, tk, big)
	claim := sha([]byte("not these bytes"))
	f = owner.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts, "sha256": claim})
	cv = f["current_version"].(map[string]any)
	if cv["checksum_state"] != "claimed" || cv["sha256"] != nil {
		t.Fatalf("claimed: %v", cv)
	}
	vs := list(owner.ok("GET", "/api/v1/nodes/"+f["id"].(string)+"/versions", nil)["items"])
	if vs[0]["checksum_state"] != "claimed" {
		t.Fatalf("versions: %v", vs[0])
	}
	check := func(name string, size int, sum string) map[string]any {
		return list(owner.ok("POST", "/api/v1/uploads/check", map[string]any{"files": []any{
			map[string]any{"parent_id": tower, "name": name, "size": size, "sha256": sum}}})["items"])[0]
	}
	if it := check("big.bin", len(big), claim); it["state"] != "different" {
		t.Fatalf("a claim counted as evidence: %v", it)
	}
	if it := check("good.bin", len(data), sha(data)); it["state"] != "present" || it["evidence"] != "sha256" {
		t.Fatalf("a verified sum isn't evidence: %v", it)
	}
}

// settleChecksum does what the worker's checksum job does once it has read
// every byte of a version (worker/src/drive_worker/jobs/checksum.py,
// confirm_claim): settle a claimed SHA-256 and say so, in one transaction.
func (e *env) settleChecksum(versionID, bytesSHA string) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, `WITH s AS (
			UPDATE versions SET checksum_state = CASE WHEN claimed_sha256 = $2 THEN 'verified' ELSE 'mismatch' END,
			       sha256 = coalesce(sha256, $2)
			WHERE id = $1 AND checksum_state = 'claimed' RETURNING checksum_state, node_id)
		INSERT INTO events (id, type, routine, actor_kind, channel, node_id, data)
		SELECT gen_random_uuid(), 'file.checksum_' || checksum_state, checksum_state = 'verified', 'system', 'system', node_id,
		       jsonb_build_object('version_id', $1::text) FROM s`, versionID, bytesSHA); err != nil {
		e.t.Fatal(err)
	}
}

// TestChangesFeedChecksumState: a desktop client uploads a large file in
// parts with its SHA-256, sees it "claimed" in the changes feed, and, once
// the worker has read the bytes, sees the same file again with "verified"
// (it may now free its local copy) or "mismatch" (it must not: it uploads
// again). The API queues the check as its own job at complete.
func TestChangesFeedChecksumState(t *testing.T) {
	e := setup(t, "")
	owner := e.as(member)
	tower := owner.mkdir(owner.root(), "Avengers Tower")
	for _, good := range []bool{true, false} {
		big := randomBytes(33 << 20)
		name := fmt.Sprintf("hull-%v.bin", good)
		cur := owner.feed("").Next
		tk := owner.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": tower, "name": name, "size": len(big), "mime": "application/octet-stream"})
		parts := putParts(t, tk, big)
		claim := sha(big)
		if !good {
			claim = sha([]byte("not these bytes"))
		}
		f := owner.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts, "sha256": claim})
		id, vid := f["id"].(string), f["current_version"].(map[string]any)["id"].(string)
		state := func(cs []map[string]any) any {
			c := findChange(cs, "upsert", id)
			if c == nil {
				return nil
			}
			return c["node"].(map[string]any)["current_version"].(map[string]any)["checksum_state"]
		}
		cs, next, _, raws := owner.pull(cur, "")
		if state(cs) != "claimed" {
			t.Fatalf("%s: not claimed in the feed: %v", name, raws)
		}
		var queued int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM jobs WHERE kind = 'checksum' AND status = 'queued' AND payload->>'version_id' = $1`, vid).Scan(&queued); err != nil || queued != 1 {
			t.Fatalf("%s: checksum jobs queued: %d %v", name, queued, err)
		}
		e.settleChecksum(vid, sha(big))
		e.settleChecksum(vid, sha(big)) // a retried job settles nothing twice
		cs, _, _, raws = owner.pull(next, "")
		want := map[bool]string{true: "verified", false: "mismatch"}[good]
		if state(cs) != want {
			t.Fatalf("%s: the feed never showed %q: %v", name, want, raws)
		}
		// Replaying from the older cursor shows it again (state, at least once).
		if cs, _, _, _ = owner.pull(cur, ""); state(cs) != want {
			t.Fatalf("%s: replay: %v", name, cs)
		}
	}
}
