package e2e

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// After the back-off ends a failed file is "not built" again (opening it
// retries), but it still says it failed last time, redacted like a live failure.
func TestGeneratedFailedLastTime(t *testing.T) {
	f := transformReadFixture(t)
	var broken atomic.Bool
	broken.Store(true)
	fakeInlineWorker(f.env, func(_ context.Context, s inlineStep) error {
		if s.Op == "test.copy" && broken.Load() {
			return errors.New("bad input")
		}
		return nil
	})
	f.reader.expect(502, "GET", f.download, nil)
	if g := f.state("failed"); g["last_failed_at"] != nil || g["last_error_step"] != nil {
		t.Fatalf("live failure carries last_*: %v", g)
	}
	f.exec("UPDATE transform_failures SET failed_at=failed_at-interval '2 minutes',retry_after=retry_after-interval '2 minutes'")
	g := f.state("not_built")
	if g["last_error_step"] != "test.copy" || g["last_error"] != "bad input" || g["last_failed_at"] == nil || g["error"] != nil || g["error_step"] != nil {
		t.Fatalf("expired failure: %v", g)
	}
	byID := f.reader.ok("GET", "/api/v1/nodes/"+f.ref, nil)["node"].(map[string]any)["generated"].(map[string]any)
	if byID["state"] != "not_built" || byID["last_error_step"] != "test.copy" || byID["last_failed_at"] == nil {
		t.Fatalf("by id: %v", byID)
	}
	// A reader who can't see the sources gets the same words a live failure gives them.
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	f.rule["outputs_public"] = true
	f.setRule()
	if g := f.state("not_built"); g["last_error"] != "Couldn't be generated" || g["last_error_step"] != "test.copy" {
		t.Fatalf("private expired failure: %v", g)
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": false})
	// Opening retries; once it's made, nothing says it failed.
	broken.Store(false)
	f.read("FIRST")
	if g := f.state("built"); g["last_failed_at"] != nil || g["last_error_step"] != nil || g["last_error"] != nil {
		t.Fatalf("built after a failure: %v", g)
	}
}

// With nothing built for the binding, an image output is not guessed at the
// size of the whole source (a frame of a video): it is capped; others aren't.
func TestGeneratedSizeEstimateByKind(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	item := h.mkdir(lib, "Item")
	const big = 3 << 20
	h.upload(h.mkdir(item, "source"), "clip.bin", "application/octet-stream", bytes.Repeat([]byte("x"), big))
	g := copyGraph()
	g["outputs"] = []any{
		map[string]any{"path": "{src.stem}.jpg", "from": map[string]any{"node": "copy", "port": "out"}},
		map[string]any{"path": "{src.stem}.glb", "from": map[string]any{"node": "copy", "port": "out"}},
		map[string]any{"path": "{src.stem}.mp4", "from": map[string]any{"node": "copy", "port": "out"}},
	}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Frames", "graph": g})
	h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": "preview"})
	preview := h.ok("GET", "/api/v1/resolve?path=/Library/Item/preview", nil)["id"].(string)
	got := map[string]map[string]any{}
	for _, n := range list(h.ok("GET", "/api/v1/nodes/"+preview+"/children", nil)["items"]) {
		got[n["name"].(string)] = n
	}
	if got["clip.jpg"]["size"] != float64(2<<20) || got["clip.glb"]["size"] != float64(big) || got["clip.mp4"]["size"] != float64(big) {
		t.Fatalf("sizes: jpg %v glb %v mp4 %v", got["clip.jpg"]["size"], got["clip.glb"]["size"], got["clip.mp4"]["size"])
	}
	for name, n := range got {
		if n["generated"].(map[string]any)["size_exact"] != false {
			t.Fatalf("%s claims an exact size: %v", name, n)
		}
	}
}

// A folder-name parameter's mistakes say what is wrong with which value.
func TestTransformParamProblems(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["folder_name"] = "preview-{size}"
	for _, c := range []struct {
		param      map[string]any
		path, want string
	}{
		{map[string]any{"min": 64, "max": 2048, "step": 64, "presets": []int{128, 100}}, "params.size.presets", "100 is not between 64 and 2048 in steps of 64"},
		{map[string]any{"min": 64, "max": 2048, "presets": []int{4096}}, "params.size.presets", "4096 is not between 64 and 2048"},
		{map[string]any{"min": 64, "max": 2048, "step": 64, "presets": []int{128, 128}}, "params.size.presets", "128 is listed twice"},
		{map[string]any{"min": 64256, "max": 2048, "step": 64}, "params.size.min", "the lowest value (64256) is above the highest (2048)"},
		{map[string]any{"values": []int{1, 2, 3}, "presets": []int{4}}, "params.size.presets", "4 is not one of the values"},
		{map[string]any{"max": 2048}, "params.size.min", "enter the lowest value as a whole number"},
		{map[string]any{"min": 64, "max": 2048, "step": 0}, "params.size.step", "the step must be a whole number above 0"},
	} {
		c.param["setting"] = "copy.quality"
		f.rule["params"] = map[string]any{"size": c.param}
		got := f.h.expect(422, "PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule)
		found := false
		for _, p := range list(got["problems"]) {
			found = found || p["path"] == c.path && p["message"] == c.want
		}
		if !found {
			t.Errorf("want %s %q: %v", c.path, c.want, got["problems"])
		}
	}
}

// The preview lists items reached through a folder shortcut, as browsing does
// (their generated folders show there), marked and checked like the rest.
func TestTransformPreviewViaShortcut(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	ch := grantTransforms(e, h, member)
	tid := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})["id"].(string)
	pub := h.mkdir(h.root(), "pub")
	v1, v2 := h.mkdir(pub, "v1"), h.mkdir(pub, "v2")
	red := h.mkdir(v1, "red")
	h.upload(h.mkdir(red, "source"), "a.txt", "text/plain", []byte("a"))
	h.upload(h.mkdir(h.mkdir(v1, "blue"), "source"), "b.txt", "text/plain", []byte("b"))
	h.upload(h.mkdir(h.mkdir(v2, "blue"), "source"), "c.txt", "text/plain", []byte("c"))
	h.expect(201, "POST", "/api/v1/nodes/"+v2+"/shortcuts", map[string]any{"target_id": red, "name": "red"})
	h.expect(201, "POST", "/api/v1/nodes/"+pub+"/shortcuts", map[string]any{"target_id": v2, "name": "current"})
	// A shortcut to a folder this rule doesn't cover makes no generated folders.
	else_ := h.mkdir(h.mkdir(h.root(), "Else"), "x")
	h.upload(h.mkdir(else_, "source"), "x.txt", "text/plain", []byte("x"))
	h.expect(201, "POST", "/api/v1/nodes/"+v2+"/shortcuts", map[string]any{"target_id": else_, "name": "ext"})
	rule := map[string]any{"anchor_id": pub, "pattern": "*/*", "transform_id": tid, "folder_name": "copies"}
	shown := func(pv map[string]any) string {
		var out []string
		for _, x := range list(pv["matches"]) {
			s := x["path"].(string)
			if x["via_shortcut"] == true {
				s += "*"
			}
			out = append(out, s)
		}
		return strings.Join(out, ",")
	}
	pv := h.ok("POST", "/api/v1/transforms/bindings/preview", rule)
	if got := shown(pv); got != "current/blue*,current/red*,v1/blue,v1/red,v2/blue,v2/red*" || len(list(pv["failures"])) != 0 {
		t.Fatalf("admin preview: %s %v", got, pv)
	}
	for _, x := range list(pv["matches"]) {
		if x["path"] == "v2/red" && x["item_id"] != red {
			t.Fatalf("via shortcut names its target: %v", x)
		}
	}
	// Through a folder the caller can't read, nothing is listed, by path or by shortcut.
	h.ok("PATCH", "/api/v1/nodes/"+v1, map[string]any{"restricted": true})
	if got := shown(ch.ok("POST", "/api/v1/transforms/bindings/preview", rule)); got != "current/blue*,v2/blue" {
		t.Fatalf("member preview: %s", got)
	}
	// Bounded: shortcuts count toward the scan cap.
	core.PreviewScanLimit = 3
	defer func() { core.PreviewScanLimit = 20000 }()
	if pv := h.ok("POST", "/api/v1/transforms/bindings/preview", rule); pv["truncated"] != true {
		t.Fatalf("scan cap: %v", pv)
	}
}
