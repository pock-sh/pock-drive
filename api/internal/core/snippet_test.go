package core

import (
	"encoding/json"
	"testing"
)

// A shot or sound window is a snippet of its time, never of the file name it
// carries as content; picture and filename chunks are no snippet at all.
func TestAddSnippetMedia(t *testing.T) {
	const name = "VID_0412.mp4"
	var h hit
	h.addSnippet(1, "image", name, map[string]any{"thumbnail": true}, "coral")
	h.addSnippet(2, "text", name, map[string]any{"filename": true}, "coral")
	if len(h.snippets) != 0 {
		t.Fatalf("picture and filename chunks: %+v", h.snippets)
	}
	shot := map[string]any{"start": 42.0, "end": 48.0, "frames": 3.0, "frame": 42.0}
	h.addSnippet(3, "video", name, shot, "coral")
	h.addSnippet(3, "video", name, shot, "coral") // the same chunk again
	h.addSnippet(4, "audio", name, map[string]any{"start": 60.0, "end": 90.0}, "coral")
	if len(h.snippets) != 2 {
		t.Fatalf("want a shot and a sound window: %+v", h.snippets)
	}
	for i, want := range []string{"video", "audio"} {
		if s := h.snippets[i]; s.Text != "" || s.Modality != want {
			t.Fatalf("snippet %d: %+v", i, s)
		}
	}
	if h.snippets[0].Locator["frame"] != 42.0 {
		t.Fatalf("shot keeps its still: %+v", h.snippets[0])
	}
	// Two media snippets with the same (empty) text are both kept, and the
	// JSON keeps "text" for clients that read it.
	b, _ := json.Marshal(h.snippets[0])
	if string(b) != `{"text":"","modality":"video","locator":{"end":48,"frame":42,"frames":3,"start":42}}` {
		t.Fatalf("json: %s", b)
	}
}

func TestAddSnippetText(t *testing.T) {
	var h hit
	h.addSnippet(1, "text", "The chillers are installed on the roof.", map[string]any{"page": 3.0}, "chillers")
	h.addSnippet(2, "text", "The chillers are installed on the roof.", map[string]any{"page": 9.0}, "chillers") // repeated header
	h.addSnippet(3, "text", "", map[string]any{"page": 4.0}, "chillers")
	if len(h.snippets) != 1 || h.snippets[0].Modality != "text" || h.snippets[0].Text == "" {
		t.Fatalf("text snippets: %+v", h.snippets)
	}
}
