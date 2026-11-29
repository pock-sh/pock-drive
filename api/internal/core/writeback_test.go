package core

import (
	"errors"
	"strings"
	"testing"
)

func TestWriteBackPolicyDefaults(t *testing.T) {
	p, problems := cleanWriteBack(nil)
	if len(problems) != 0 || p.Mode != WriteBackRefuse || len(p.Accept) != 1 || p.Accept[0] != "**" ||
		p.MaxBytes != 16<<20 || p.KeepDays != 30 || p.QuotaBytes != 1<<30 || p.ServiceID != nil {
		t.Fatalf("defaults: %+v %v", p, problems)
	}
	// A binding stored before write-backs (NULL) reads as refuse.
	if (WriteBackPolicy{}).normalized().Mode != WriteBackRefuse {
		t.Fatal("zero policy isn't refuse")
	}
}

func TestWriteBackPolicyProblems(t *testing.T) {
	long := strings.Repeat("a", 257)
	for _, c := range []struct {
		in   WriteBackPolicy
		path string
	}{
		{WriteBackPolicy{Mode: "maybe"}, "write_back.mode"},
		{WriteBackPolicy{Mode: "capture", MaxBytes: MaxWriteBackBytes + 1}, "write_back.max_bytes"},
		{WriteBackPolicy{Mode: "capture", MaxBytes: -1}, "write_back.max_bytes"},
		{WriteBackPolicy{Mode: "capture", KeepDays: 366}, "write_back.keep_days"},
		{WriteBackPolicy{Mode: "capture", KeepDays: -1}, "write_back.keep_days"},
		{WriteBackPolicy{Mode: "capture", MaxBytes: 2 << 20, QuotaBytes: 1 << 20}, "write_back.quota_bytes"},
		{WriteBackPolicy{Mode: "capture", QuotaBytes: 65 << 30}, "write_back.quota_bytes"},
		{WriteBackPolicy{Mode: "capture", Accept: []string{long}}, "write_back.accept[0]"},
		{WriteBackPolicy{Mode: "capture", Accept: make([]string, 33)}, "write_back.accept"},
	} {
		in := c.in
		_, problems := cleanWriteBack(&in)
		found := false
		for _, p := range problems {
			found = found || p.Path == c.path
		}
		if !found {
			t.Errorf("%+v: want a problem at %s, got %v", c.in, c.path, problems)
		}
	}
	ok := WriteBackPolicy{Mode: "signal", Accept: []string{"*.json", "maps/**"}, MaxBytes: 1, KeepDays: 365, QuotaBytes: 64 << 30}
	if _, problems := cleanWriteBack(&ok); len(problems) != 0 {
		t.Fatalf("valid policy: %v", problems)
	}
}

func TestWriteBackAccepts(t *testing.T) {
	p := WriteBackPolicy{Accept: []string{"*.json", "maps/**"}}.normalized()
	for path, want := range map[string]bool{
		"revit-material.json": true, "sub/revit-material.json": false, "maps/a.png": true, "maps/x/y.png": true,
		"a.txt": false, "maps": true,
	} {
		if got := p.accepts(path); got != want {
			t.Errorf("accepts(%q) = %v, want %v", path, got, want)
		}
	}
	if !(WriteBackPolicy{}).normalized().accepts("deep/down/file.bin") {
		t.Error("** takes everything")
	}
}

func TestWriteBackNoise(t *testing.T) {
	for _, n := range []string{".DS_Store", "._a.txt", "Thumbs.db", "thumbs.db", "desktop.ini", "Desktop.ini", "$RECYCLE.BIN",
		"System Volume Information", ".TemporaryItems", ".fuse_hidden0001", ".nfs000123", ".Trash-1000", "ehthumbs_vista.db"} {
		if !WriteBackJunk(n) {
			t.Errorf("%q isn't junk", n)
		}
	}
	for _, n := range []string{"~$report.docx", ".~lock.a.odt#", "~WRD0001.tmp", "a.TMP", "a.swp", "x.crdownload",
		"a.txt.sb-0123abcd-AbCdEf", "#a.txt#", "a.txt~", ".#a.txt", ".goutputstream-ABC123", "file.part",
		"(A Document Being Saved By TextEdit)", "(A Document Being Saved By Pages 2)"} {
		if !WriteBackTemp(n) {
			t.Errorf("%q isn't temporary", n)
		}
	}
	for _, n := range []string{"revit-material.json", "a.txt", "plan.pdf", "tmp", "sb-0123abcd", "~notes.txt", "partial.json", "(A Document)", "A Document Being Saved By X"} {
		if WriteBackJunk(n) || WriteBackTemp(n) {
			t.Errorf("%q is a real name", n)
		}
	}
}

func TestWriteBackResult(t *testing.T) {
	if WriteBackResult(WriteBackOutcome{Mode: WriteBackCapture}) != nil {
		t.Fatal("capture refused")
	}
	if err := WriteBackResult(WriteBackOutcome{Mode: WriteBackSignal}); !errors.Is(err, ErrForbidden) || errors.Is(err, ErrGeneratedWriteRecorded) {
		t.Fatalf("unrecorded signal: %v", err)
	}
	id := newID()
	err := WriteBackResult(WriteBackOutcome{ID: &id, Mode: WriteBackSignal, Recorded: true})
	if !errors.Is(err, ErrGeneratedWriteRecorded) || errors.Is(err, ErrForbidden) {
		t.Fatalf("recorded signal: %v", err)
	}
}
