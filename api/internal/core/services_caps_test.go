package core

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestWithCapabilitiesKeepsOmittedKeys(t *testing.T) {
	cur := Capabilities{APIAccess: true, Webhooks: true, AccessCheck: true}
	got, err := withCapabilities(cur, json.RawMessage(`{"mount": true}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Capabilities{APIAccess: true, Webhooks: true, AccessCheck: true, Mount: true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got, _ := withCapabilities(cur, json.RawMessage(`{"webhooks": false}`)); got.Webhooks || !got.APIAccess || !got.AccessCheck {
		t.Fatalf("turning one off: %+v", got)
	}
	if _, err := withCapabilities(cur, json.RawMessage(`{"teleport": true}`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown key: %v", err)
	}
	if capabilitiesSent(nil) || capabilitiesSent(json.RawMessage("null")) || !capabilitiesSent(json.RawMessage("{}")) {
		t.Fatal("capabilitiesSent")
	}
}
