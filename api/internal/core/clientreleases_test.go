package core

import (
	"strings"
	"testing"
)

const goodManifest = `{"schema":1,"product":"pock-drive","channel":"stable","version":"1.4.2","published_at":"2026-11-01T00:00:00Z",
"rollback":false,"notes":"","artifacts":[{"platform":"windows-x64","role":"installer","file":"Setup.exe",
"url":"/api/client/v1/artifacts/1.4.2/Setup.exe","size":10,"sha256":"` + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" + `"}]}`

func TestParseReleaseManifest(t *testing.T) {
	if _, err := ParseReleaseManifest([]byte(goodManifest)); err != nil {
		t.Fatalf("good manifest: %v", err)
	}
	for name, bad := range map[string]string{
		// Go would keep the second value; another parser the first.
		"repeated top-level key": strings.Replace(goodManifest, `"notes":""`, `"notes":"","notes":"other"`, 1),
		"repeated nested key":    strings.Replace(goodManifest, `"size":10,`, `"size":10,"size":10,`, 1),
		"unknown key":            strings.Replace(goodManifest, `"notes":""`, `"notes":"","extra":1`, 1),
		"trailing data":          goodManifest + `{}`,
		"other url":              strings.Replace(goodManifest, `"/api/client/v1/artifacts/1.4.2/Setup.exe"`, `"https://example.com/x.exe"`, 1),
		"min_supported above":    strings.Replace(goodManifest, `"notes":""`, `"notes":"","min_supported":"2.0.0"`, 1),
		"bad channel":            strings.Replace(goodManifest, `"stable"`, `"nightly"`, 1),
		"path in file":           strings.ReplaceAll(goodManifest, `Setup.exe`, `..Setup.exe`),
	} {
		if _, err := ParseReleaseManifest([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Repeated keys in different objects are fine.
	two := strings.Replace(goodManifest, `}]}`, `},{"platform":"windows-x64","role":"update","file":"u.exe","url":"/api/client/v1/artifacts/1.4.2/u.exe","size":1,"sha256":"`+strings.Repeat("a", 64)+`"}]}`, 1)
	if _, err := ParseReleaseManifest([]byte(two)); err != nil {
		t.Fatalf("two artifacts: %v", err)
	}
}

func TestCompareSemver(t *testing.T) {
	ordered := []string{"0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.10.0", "2.0.0"}
	for i := range ordered {
		for j := range ordered {
			want := cmpInt(i, j)
			if got := compareSemver(ordered[i], ordered[j]); got != want {
				t.Errorf("compare(%s, %s) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}
