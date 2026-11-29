package core

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestCleanUntrusted(t *testing.T) {
	for in, want := range map[string]string{
		"  Sam   Smith ":            "Sam Smith",
		"Sam\u202eevil\u200b":       "Samevil",
		"line\nbreak\ttab":          "line break tab",
		"\x00\x07":                  "",
		"Avengers Tower – drawings": "Avengers Tower – drawings",
	} {
		if got := cleanUntrusted(in, 80); got != want {
			t.Errorf("cleanUntrusted(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanUntrusted("abcdefghij", 5); []rune(got)[len([]rune(got))-1] != '…' || len([]rune(got)) != 5 {
		t.Errorf("truncation: %q", got)
	}
}

func TestPlural(t *testing.T) {
	if plural(1, "file") != "1 file" || plural(12, "file") != "12 files" {
		t.Fatal(plural(1, "file"), plural(12, "file"))
	}
}

// emailish stands in for a second provider: off unless the person turns it on.
type emailish struct{}

func (emailish) ID() string                                            { return "email" }
func (emailish) DefaultOn(string) bool                                 { return false }
func (emailish) Deliver(context.Context, pgx.Tx, []NotifyChange) error { return nil }

func TestNotifyWantsFollowsPrefs(t *testing.T) {
	in, mail := notifyProvider("inapp"), emailish{}
	if in == nil {
		t.Fatal("the in-app provider is not registered")
	}
	none := map[string]map[string]bool{}
	if !notifyWants(none, "link.upload", in) || notifyWants(none, "link.upload", mail) {
		t.Fatal("defaults: in-app on, a new channel off")
	}
	on := map[string]map[string]bool{"link.upload": {"email": true}}
	if !notifyWants(on, "link.upload", mail) || notifyWants(on, "share.received", mail) {
		t.Fatal("a channel turned on for one kind only")
	}
}

func TestSizeTextMatchesTheWebApp(t *testing.T) {
	// web/src/lib/format.ts formatBytes: one unit convention app-wide.
	for n, want := range map[int64]string{0: "0 B", 313: "313 B", 1023: "1023 B", 1024: "1 KB", 1252: "1.2 KB", 1536: "1.5 KB", 150 * 1024: "150 KB", 5 << 20: "5 MB", 3 << 30: "3 GB"} {
		if got := sizeText(n); got != want {
			t.Errorf("sizeText(%d) = %q, want %q", n, got, want)
		}
	}
}
