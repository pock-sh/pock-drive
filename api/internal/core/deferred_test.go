package core

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParseProcessing(t *testing.T) {
	for in, want := range map[string]string{"": "", "normal": "", "deferred": "deferred", "none": "none"} {
		if got, err := parseProcessing(in); err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"later", "DEFERRED", "Normal", " none"} {
		_, err := parseProcessing(in)
		var e *Error
		if !errors.Is(err, ErrInvalid) || !errors.As(err, &e) || e.Extra["field"] != "processing" {
			t.Fatalf("%q: %v", in, err)
		}
	}
}

func TestCheckProcessing(t *testing.T) {
	with := &User{Capabilities: Capabilities{DeferProcessing: true}}
	without := &User{}
	link := uuid.New()
	for _, c := range []struct {
		name string
		a    Actor
		mode string
		ok   bool
	}{
		{"normal needs nothing", Actor{User: without}, "", true},
		{"normal for a link visitor", Actor{LinkID: &link}, "", true},
		{"deferred with the capability", Actor{User: with}, "deferred", true},
		{"none with the capability", Actor{User: with}, "none", true},
		{"deferred without", Actor{User: without}, "deferred", false},
		{"none without", Actor{User: without}, "none", false},
		{"through a share link", Actor{User: with, LinkID: &link}, "deferred", false},
		{"nobody", Actor{}, "none", false},
	} {
		err := checkProcessing(c.a, c.mode)
		if c.ok != (err == nil) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if err != nil && (!errors.Is(err, ErrProcessingNotAllowed) || !errors.Is(err, ErrForbidden)) {
			t.Fatalf("%s: wrong code %v", c.name, err)
		}
	}
}

func TestDeferredQuiet(t *testing.T) {
	for set, want := range map[time.Duration]time.Duration{
		0: DefaultDeferredQuiet, -1: 0, 5 * time.Minute: 5 * time.Minute, 5 * time.Hour: MaxDeferredQuiet,
	} {
		if got := (&Service{DeferredQuiet: set}).deferredQuiet(); got != want {
			t.Fatalf("%v: %v", set, got)
		}
	}
	if processingName("") != "normal" || processingName("none") != "none" {
		t.Fatal("processingName")
	}
}
