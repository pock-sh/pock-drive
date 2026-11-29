package scriptdecl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// A bundle is a repository release as one .tar.gz (overview §4.15): an
// admin uploads it (built by the repository's CI or by `opj`), the drive
// stores it by its sha256 and reads its scripts from it. A changed bundle
// is a new bundle, and every script in it a new version that needs
// approval.

// Bundle limits.
const (
	MaxBundleBytes   = 8 << 20  // the .tar.gz as uploaded
	maxUnpackedBytes = 32 << 20 // all its files
	maxBundleFile    = 4 << 20  // one file
	maxBundleEntries = 1000
	maxReleaseBytes  = 16 << 10
)

// Bundle is a checked bundle.
type Bundle struct {
	SHA256  string
	Size    int64
	Repo    string
	Tag     string
	Commit  string
	Version string
	Release json.RawMessage // release.json as shipped (bounded), or null
	Files   []BundleFile
	Scripts []BundleScript
}

// BundleFile is one file in a bundle.
type BundleFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// BundleScript is one script in a bundle.
type BundleScript struct {
	Path   string
	Source string
	SHA256 string
}

var (
	repoRE   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// ReadBundle checks and reads a bundle. source names the repository when
// the bundle has no release.json (it must then be given).
func ReadBundle(b []byte, source string) (*Bundle, error) {
	if len(b) > MaxBundleBytes {
		return nil, fmt.Errorf("the bundle is over %d bytes", MaxBundleBytes)
	}
	sum := sha256.Sum256(b)
	out := &Bundle{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("the bundle is not a .tar.gz")
	}
	tr := tar.NewReader(zr)
	files := map[string][]byte{}
	var total int64
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the bundle is not a readable .tar.gz: %v", err)
		}
		if n >= maxBundleEntries {
			return nil, fmt.Errorf("the bundle has more than %d entries", maxBundleEntries)
		}
		p, err := cleanBundlePath(h.Name)
		if err != nil {
			return nil, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		case tar.TypeXGlobalHeader:
			continue
		default:
			return nil, fmt.Errorf("%s: only files and folders may be in a bundle (no links or devices)", p)
		}
		if p == "" {
			continue
		}
		if _, dup := files[p]; dup {
			return nil, fmt.Errorf("%s: twice in the bundle", p)
		}
		if h.Size > maxBundleFile {
			return nil, fmt.Errorf("%s: over %d bytes", p, maxBundleFile)
		}
		total += h.Size
		if total > maxUnpackedBytes {
			return nil, fmt.Errorf("the bundle unpacks to more than %d bytes", maxUnpackedBytes)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxBundleFile+1))
		if err != nil || int64(len(data)) != h.Size {
			return nil, fmt.Errorf("%s: could not be read", p)
		}
		files[p] = data
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		s := sha256.Sum256(files[p])
		out.Files = append(out.Files, BundleFile{Path: p, Size: int64(len(files[p])), SHA256: hex.EncodeToString(s[:])})
	}
	if rel, ok := files["release.json"]; ok {
		if len(rel) > maxReleaseBytes {
			return nil, fmt.Errorf("release.json is over %d bytes", maxReleaseBytes)
		}
		var r struct {
			Repo      string `json:"repo"`
			Tag       string `json:"tag"`
			CommitSHA string `json:"commit_sha"`
			Version   string `json:"version"`
		}
		if err := json.Unmarshal(rel, &r); err != nil {
			return nil, fmt.Errorf("release.json: %v", err)
		}
		if r.CommitSHA != "" && !commitRE.MatchString(r.CommitSHA) {
			return nil, errors.New("release.json: commit_sha must be 40 lower-case hex characters")
		}
		out.Repo, out.Tag, out.Commit, out.Version, out.Release = r.Repo, cutStr(r.Tag, 100), r.CommitSHA, cutStr(r.Version, 40), rel
	}
	if out.Repo == "" {
		out.Repo = source
	}
	if !repoRE.MatchString(out.Repo) {
		return nil, errors.New("the bundle needs a repository name: release.json \"repo\", or the source field (letters, digits, . _ -)")
	}
	scriptPaths, err := bundleScriptPaths(files)
	if err != nil {
		return nil, err
	}
	if len(scriptPaths) == 0 {
		return nil, errors.New("the bundle has no scripts (format.json components.scripts, or scripts/*.lua)")
	}
	for _, p := range scriptPaths {
		src, ok := files[p]
		switch {
		case !ok:
			return nil, fmt.Errorf("%s: listed in format.json but not in the bundle", p)
		case len(src) > 256<<10:
			return nil, fmt.Errorf("%s: a script is at most 256 KiB", p)
		case !utf8.Valid(src):
			return nil, fmt.Errorf("%s: a script must be UTF-8 text", p)
		}
		s := sha256.Sum256(src)
		out.Scripts = append(out.Scripts, BundleScript{Path: p, Source: string(src), SHA256: hex.EncodeToString(s[:])})
	}
	return out, nil
}

func cutStr(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// cleanBundlePath accepts relative paths without "..", backslashes or
// control characters ("./" in front is dropped).
func cleanBundlePath(p string) (string, error) {
	q := strings.TrimPrefix(p, "./")
	q = strings.TrimSuffix(q, "/")
	if q == "." || q == "" {
		return "", nil
	}
	if len(q) > 300 || strings.HasPrefix(q, "/") || strings.Contains(q, `\`) || path.Clean(q) != q ||
		slices.Contains(strings.Split(q, "/"), "..") || strings.IndexFunc(q, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", fmt.Errorf("%q: not an allowed path in a bundle", cutStr(p, 100))
	}
	return q, nil
}

// bundleScriptPaths: format.json components.scripts[].path, or else every
// scripts/*.lua.
func bundleScriptPaths(files map[string][]byte) ([]string, error) {
	if f, ok := files["format.json"]; ok {
		var fj struct {
			Components struct {
				Scripts []struct {
					Path string `json:"path"`
				} `json:"scripts"`
			} `json:"components"`
		}
		if err := json.Unmarshal(f, &fj); err != nil {
			return nil, fmt.Errorf("format.json: %v", err)
		}
		if len(fj.Components.Scripts) > 0 {
			var out []string
			for _, s := range fj.Components.Scripts {
				p, err := cleanBundlePath(s.Path)
				if err != nil || p == "" || !strings.HasSuffix(p, ".lua") {
					return nil, fmt.Errorf("format.json: script path %q", cutStr(s.Path, 100))
				}
				if !slices.Contains(out, p) {
					out = append(out, p)
				}
			}
			if len(out) > 50 {
				return nil, errors.New("format.json lists more than 50 scripts")
			}
			return out, nil
		}
	}
	var out []string
	for p := range files {
		if dir, name := path.Split(p); dir == "scripts/" && strings.HasSuffix(name, ".lua") {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	if len(out) > 50 {
		return nil, errors.New("the bundle has more than 50 scripts")
	}
	return out, nil
}

// BuildBundle makes a bundle from files (path → content), deterministic:
// sorted paths, no times or owners. Tests and the example use it; CI and
// `opj` build the real ones.
func BuildBundle(files map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if err := tw.WriteHeader(&tar.Header{Name: p, Mode: 0o644, Size: int64(len(files[p])), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(files[p]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
