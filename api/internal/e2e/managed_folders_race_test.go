package e2e

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestManagedFoldersConcurrentClaims: a claim racing another claim, a move
// or a trash that changes what is above or below it never leaves one
// service's tree inside another's, nor a managed folder in the trash. The
// TreeCheck hook holds each operation just before it reads the tree until
// the other one is there too (or a second has passed: an operation that
// waits for the claims lock never gets there), so without that lock both
// would read the tree before either commits, every time.
func TestManagedFoldersConcurrentClaims(t *testing.T) {
	f := mfSetup(t)
	claim := map[string]any{"managed_tree": true}
	var here atomic.Int32
	f.e.svc.Hooks.TreeCheck = func(string) {
		here.Add(1)
		for end := time.Now().Add(time.Second); here.Load() < 2 && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
	}
	defer func() { f.e.svc.Hooks.TreeCheck = nil }()
	race := func(a, b func() (int, []byte)) (int, int, string) {
		here.Store(0)
		var ca, cb int
		var ba, bb []byte
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); ca, ba = a() }()
		go func() { defer wg.Done(); cb, bb = b() }()
		wg.Wait()
		return ca, cb, fmt.Sprintf("%d %s / %d %s", ca, ba, cb, bb)
	}
	// What must never be: two services' trees nested, or a managed folder
	// below something in the trash.
	broken := func() (nested, inTrash int) {
		ctx := f.e.ctx
		if err := f.e.pool.QueryRow(ctx, `SELECT count(*) FROM node_paths p
			JOIN nodes a ON a.id = p.ancestor_id JOIN nodes d ON d.id = p.descendant_id
			WHERE p.depth > 0 AND a.managed_tree_by IS NOT NULL AND d.managed_tree_by IS NOT NULL
			  AND a.managed_tree_by <> d.managed_tree_by`).Scan(&nested); err != nil {
			t.Fatal(err)
		}
		if err := f.e.pool.QueryRow(ctx, `SELECT count(*) FROM nodes r
			JOIN node_paths p ON p.descendant_id = r.id AND p.depth > 0 JOIN nodes x ON x.id = p.ancestor_id
			WHERE r.managed_tree_by IS NOT NULL AND x.trashed_at IS NOT NULL`).Scan(&inTrash); err != nil {
			t.Fatal(err)
		}
		return
	}
	ok := func(code int) bool { return code == 200 || code == 204 }

	for i := 0; i < 3; i++ {
		// Two services claim a folder and a folder inside it at once.
		a := f.ch.mkdir(f.lib, fmt.Sprintf("Nested %d", i))
		b := f.ch.mkdir(a, "inner")
		ca, cb, raw := race(
			func() (int, []byte) { return mfCall(f.owner, "PATCH", "/api/v1/nodes/"+a, claim) },
			func() (int, []byte) { return mfCall(f.other, "PATCH", "/api/v1/nodes/"+b, claim) },
		)
		if n, _ := broken(); n != 0 || ok(ca) == ok(cb) {
			t.Fatalf("round %d, claim vs claim: nested trees %d (%s)", i, n, raw)
		}

		// A claim, and a move that brings another service's tree below it.
		x := f.ch.mkdir(f.stage, fmt.Sprintf("Crate %d", i))
		y := f.ch.mkdir(x, "theirs")
		f.other.ok("PATCH", "/api/v1/nodes/"+y, claim)
		m := f.ch.mkdir(f.lib, fmt.Sprintf("Shelf %d", i))
		ca, cb, raw = race(
			func() (int, []byte) { return mfCall(f.owner, "PATCH", "/api/v1/nodes/"+m, claim) },
			func() (int, []byte) { return mfCall(f.ch, "PATCH", "/api/v1/nodes/"+x, map[string]any{"parent_id": m}) },
		)
		if n, _ := broken(); n != 0 || ok(ca) == ok(cb) {
			t.Fatalf("round %d, claim vs move: nested trees %d (%s)", i, n, raw)
		}

		// A claim, and the trash taking its parent.
		p := f.ch.mkdir(f.lib, fmt.Sprintf("Bin %d", i))
		c := f.ch.mkdir(p, "kept")
		ca, cb, raw = race(
			func() (int, []byte) { return mfCall(f.owner, "PATCH", "/api/v1/nodes/"+c, claim) },
			func() (int, []byte) { return mfCall(f.ch, "DELETE", "/api/v1/nodes/"+p, nil) },
		)
		if _, n := broken(); n != 0 || ok(ca) == ok(cb) {
			t.Fatalf("round %d, claim vs trash: managed folders in the trash %d (%s)", i, n, raw)
		}
	}
}
