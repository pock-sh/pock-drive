package scriptdecl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func TestReadBundle(t *testing.T) {
	b, err := BuildBundle(map[string][]byte{
		"release.json":       []byte(`{"repo":"avengers-scripts","tag":"v0.1.0","commit_sha":"0123456789abcdef0123456789abcdef01234567","version":"0.1.0"}`),
		"scripts/tower.lua":  []byte(`return drive.script { api = 1 }`),
		"scripts/notes.txt":  []byte(`not a script`),
		"wizard/x/tower.lua": []byte(`not listed`),
	})
	if err != nil {
		t.Fatal(err)
	}
	bd, err := ReadBundle(b, "")
	if err != nil {
		t.Fatal(err)
	}
	if bd.Repo != "avengers-scripts" || len(bd.Scripts) != 1 || bd.Scripts[0].Path != "scripts/tower.lua" || len(bd.Files) != 4 || len(bd.SHA256) != 64 {
		t.Fatalf("%+v", bd)
	}
	again, _ := BuildBundle(map[string][]byte{"release.json": []byte(`{"repo":"avengers-scripts","tag":"v0.1.0","commit_sha":"0123456789abcdef0123456789abcdef01234567","version":"0.1.0"}`),
		"scripts/tower.lua": []byte(`return drive.script { api = 1 }`), "scripts/notes.txt": []byte(`not a script`), "wizard/x/tower.lua": []byte(`not listed`)})
	if bd2, _ := ReadBundle(again, ""); bd2.SHA256 != bd.SHA256 {
		t.Fatal("not deterministic")
	}
	// format.json chooses the scripts.
	b, _ = BuildBundle(map[string][]byte{"format.json": []byte(`{"components":{"scripts":[{"name":"t","path":"lua/t.lua"}]}}`), "lua/t.lua": []byte(`x`)})
	if bd, err := ReadBundle(b, "repo"); err != nil || bd.Scripts[0].Path != "lua/t.lua" || bd.Repo != "repo" {
		t.Fatalf("%v %+v", err, bd)
	}
}

func tarGz(t *testing.T, hdrs ...*tar.Header) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, h := range hdrs {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
		}
	}
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

func TestReadBundleRefuses(t *testing.T) {
	reg := func(name string, size int64) *tar.Header {
		return &tar.Header{Name: name, Size: size, Mode: 0o644, Typeflag: tar.TypeReg}
	}
	cases := []struct {
		name string
		b    []byte
		want string
	}{
		{"not gzip", []byte("plain"), "not a .tar.gz"},
		{"dotdot", tarGz(t, reg("../escape.lua", 1)), "not an allowed path"},
		{"absolute", tarGz(t, reg("/etc/x.lua", 1)), "not an allowed path"},
		{"symlink", tarGz(t, &tar.Header{Name: "scripts/a.lua", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink}), "no links"},
		{"duplicate", tarGz(t, reg("scripts/a.lua", 1), reg("scripts/a.lua", 1)), "twice"},
		{"too big file", tarGz(t, reg("scripts/a.lua", maxBundleFile+1)), "over"},
		{"no repo", tarGz(t, reg("README.md", 1)), "needs a repository name"},
		{"no scripts with source", tarGz(t, reg("README.md", 1)), "no scripts"},
		{"large script", tarGz(t, reg("scripts/a.lua", 256<<10+1)), "at most 256 KiB"},
	}
	for _, c := range cases {
		source := ""
		if strings.Contains(c.name, "source") || c.name == "large script" {
			source = "repo"
		}
		if _, err := ReadBundle(c.b, source); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if _, err := ReadBundle(make([]byte, MaxBundleBytes+1), "r"); err == nil {
		t.Error("oversize accepted")
	}
}
