package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestManagedFoldersDAVSafeSave pins what an app's "safe save" over WebDAV
// does inside a managed folder for an editor who isn't the service (docs
// api.md "Managed folders", WebDAV). Outside one, the WebDAV layer turns
// "write a temporary file, then MOVE it over the original" into a new
// version of the original; inside, the first step (a new name) is
// structure, so it is refused with 403 naming the service, and every flow
// stops there with nothing changed: no temporary left behind, no new
// version, the original in place. Saving in place (PUT, under a LOCK or
// not) is a new version and goes through.
func TestManagedFoldersDAVSafeSave(t *testing.T) {
	f := mfSetup(t)
	tr := f.tree("Saved")
	d := f.e.dav(f.br.tokenFor("Explorer", nil))
	base := "/dav/Library/Saved"
	dest := func(p string) map[string]string {
		return map[string]string{"Destination": f.e.ts.URL + base + "/" + p, "Overwrite": "T"}
	}
	versions := func() (n int) {
		if err := f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM versions WHERE node_id = $1`, tr.file).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before, v0 := f.snapshot(tr), versions()

	type step struct {
		method, path string
		hdr          map[string]string
		body         string
		want         int
	}
	for name, flow := range map[string][]step{
		// macOS (sandboxed apps): write a temporary name, MOVE it over.
		"temp then move over": {
			{"PUT", "m.txt.sb-1a2b3c4d-AbCdEf", nil, "via mac temp", 403},
			{"MOVE", "m.txt.sb-1a2b3c4d-AbCdEf", dest("m.txt"), "", 404},
		},
		// Word: write a temp, move the original aside, move the temp in.
		"temp, original aside, temp in": {
			{"PUT", "~WRL0001.tmp", nil, "via word temp", 403},
			{"MOVE", "m.txt", dest("~WRL0002.tmp"), "", 403},
			{"MOVE", "~WRL0001.tmp", dest("m.txt"), "", 404},
		},
		// Editors that delete the original before renaming.
		"create, delete, move": {
			{"PUT", "m.txt.tmp", nil, "via generic temp", 403},
			{"DELETE", "m.txt", nil, "", 403},
			{"MOVE", "m.txt.tmp", dest("m.txt"), "", 404},
		},
	} {
		for _, s := range flow {
			code, b, _ := d.do(s.method, base+"/"+s.path, strings.NewReader(s.body), s.hdr)
			if code != s.want || (code == 403 && !strings.Contains(string(b), "Library service")) {
				t.Fatalf("%s: %s %s: %d %s, want %d", name, s.method, s.path, code, b, s.want)
			}
		}
	}
	if !slices.Equal(before, f.snapshot(tr)) || versions() != v0 {
		t.Fatal("a refused safe save changed the folder or the file")
	}

	// Saving in place, under a lock as Office and Finder do: a new version.
	_, _, h := d.do("LOCK", base+"/m.txt", strings.NewReader(lockBody), map[string]string{"Timeout": "Second-60"})
	tok := h.Get("Lock-Token")
	if tok == "" {
		t.Fatal("LOCK gave no token")
	}
	d.expect(204, "PUT", base+"/m.txt", strings.NewReader("saved in place"), map[string]string{"If": "(" + tok + ")"})
	d.expect(204, "UNLOCK", base+"/m.txt", nil, map[string]string{"Lock-Token": tok})
	if versions() != v0+1 {
		t.Fatalf("in-place save: %d versions, want %d", versions(), v0+1)
	}
	if got, _ := d.expect(200, "GET", base+"/m.txt", nil, nil); string(got) != "saved in place" {
		t.Fatalf("after the in-place save: %q", got)
	}
	if !slices.Equal(before, f.snapshot(tr)) {
		t.Fatal("an in-place save changed the folder")
	}
}
