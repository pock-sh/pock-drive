package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// Review of #140, smaller items: a custom event's payload had only
// strings that were exactly a uuid blanked for a receiver that can't read
// the item, so an id inside text ("see <id>"), in braces, upper case or
// without hyphens went through. What a payload may carry is now: numbers,
// true or false, an item id on its own (canonical form: blanked for a
// receiver that can't read it), and text with nothing id-shaped in it;
// lists of those. Anything else is refused when emitted, and blanked when
// delivered (a payload stored before this rule).
func TestScriptPayloadCarriesIDsOnlyAsIDs(t *testing.T) {
	const id = "0193a6f4-5b8c-7d2e-9f10-112233445566"
	idShaped := []string{
		"see " + id,
		"{" + id + "}",
		"urn:uuid:" + id,
		strings.ToUpper(id),
		strings.ReplaceAll(id, "-", ""),
		"a/" + strings.ReplaceAll(id, "-", "") + "/b",
	}
	emit := func(v any) (map[string]any, bool) {
		b, _ := json.Marshal(map[string]any{"x": v})
		out, herr := emitPayload([]json.RawMessage{json.RawMessage(`"n"`), json.RawMessage(`"id"`), b})
		return out, herr == nil
	}
	for _, s := range idShaped {
		if _, ok := emit(s); ok {
			t.Errorf("emitted: %q", s)
		}
		if _, ok := emit([]any{"fine", s}); ok {
			t.Errorf("emitted in a list: %q", s)
		}
	}
	for _, v := range []any{id, "plain text", "deadbeef", 3, true, []any{id, "x", 2}} {
		if _, ok := emit(v); !ok {
			t.Errorf("refused: %v", v)
		}
	}

	// Delivered: an id on its own is the receiver's to read or not; text
	// with an id in it (stored before the rule) is blanked.
	readable := func(ok bool) func(any) (any, error) {
		return func(v any) (any, error) {
			if ok {
				return v, nil
			}
			return nil, nil
		}
	}
	for _, s := range idShaped {
		for _, can := range []bool{true, false} {
			if got, err := payloadValue(readable(can), s); err != nil || got != nil {
				t.Errorf("delivered %q (readable %v): %v %v", s, can, got, err)
			}
		}
	}
	if got, _ := payloadValue(readable(true), id); got != id {
		t.Errorf("a readable id: %v", got)
	}
	if got, _ := payloadValue(readable(false), id); got != nil {
		t.Errorf("an unreadable id: %v", got)
	}
	if got, _ := payloadValue(readable(false), "plain text"); got != "plain text" {
		t.Errorf("text: %v", got)
	}
}
