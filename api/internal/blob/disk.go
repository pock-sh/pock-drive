package blob

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DiskOptions configures local filesystem object storage.
type DiskOptions struct {
	Dir       string // root data directory (objects/, multipart/, .tmp/)
	PublicURL string // origin for signed /_blob/* URLs
	Secret    []byte // HMAC key for signed upload/download URLs
}

// DiskStore stores objects on local disk and serves HMAC-signed presigned URLs
// at /_blob/* so browser uploads, multipart resume, Range streaming, and
// downloads work identically to S3.
type DiskStore struct {
	root       string
	objects    string
	multipart  string
	tmp        string
	publicURL  string
	secret     []byte
	hostMu     sync.RWMutex
	hostMounts map[string]string
}

func NewDisk(o DiskOptions) (*DiskStore, error) {
	if strings.TrimSpace(o.Dir) == "" {
		return nil, errors.New("disk storage requires Dir")
	}
	abs, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	d := &DiskStore{
		root:      abs,
		objects:   filepath.Join(abs, "objects"),
		multipart: filepath.Join(abs, "multipart"),
		tmp:       filepath.Join(abs, ".tmp"),
		publicURL:  strings.TrimRight(o.PublicURL, "/"),
		secret:     append([]byte(nil), o.Secret...),
		hostMounts: map[string]string{},
	}
	for _, dir := range []string{d.objects, d.multipart, d.tmp} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// AddHostMount registers a read-accessible host filesystem root under key prefix
// "host:<name>/<relPath>". Writes/deletes on host: keys are always refused by DiskStore.
func (d *DiskStore) AddHostMount(name, dir string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, `/\:`) || strings.ContainsRune(name, 0) {
		return errors.New("invalid host mount name")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err == nil {
		abs = real
	}
	d.hostMu.Lock()
	if d.hostMounts == nil {
		d.hostMounts = map[string]string{}
	}
	d.hostMounts[name] = abs
	d.hostMu.Unlock()
	return nil
}

// readKeyPath resolves normal object keys under d.objects as well as registered
// "host:<mount>/<relPath>" keys (strictly contained inside the mount root).
func (d *DiskStore) readKeyPath(key string) (string, error) {
	if !strings.HasPrefix(key, "host:") {
		return d.keyPath(key)
	}
	rest := strings.TrimPrefix(key, "host:")
	mountName, relRaw, ok := strings.Cut(rest, "/")
	if !ok || mountName == "" || relRaw == "" || strings.ContainsRune(rest, 0) {
		return "", errors.New("invalid host object key")
	}
	d.hostMu.RLock()
	root, exists := d.hostMounts[mountName]
	d.hostMu.RUnlock()
	if !exists || root == "" {
		return "", errors.New("unknown host mount")
	}
	slashed := strings.ReplaceAll(relRaw, "\\", "/")
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", errors.New("invalid host object key")
		}
	}
	cleaned := path.Clean("/" + slashed)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" || rel == "." || strings.HasPrefix(rel, "..") {
		return "", errors.New("invalid host object key")
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	if full != root && !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return "", errors.New("host object key escapes mount root")
	}
	if real, err := filepath.EvalSymlinks(full); err == nil {
		if real != root && !strings.HasPrefix(real, root+string(filepath.Separator)) {
			return "", errors.New("host symlink escapes mount root")
		}
	}
	return full, nil
}

func (d *DiskStore) keyPath(key string) (string, error) {
	if strings.HasPrefix(key, "host:") {
		return "", errors.New("direct writes to host mount keys are not allowed")
	}
	if key == "" || strings.ContainsRune(key, 0) || strings.HasPrefix(key, "/") || strings.HasPrefix(key, "\\") {
		return "", errors.New("invalid object key")
	}
	slashed := strings.ReplaceAll(key, "\\", "/")
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", errors.New("invalid object key")
		}
	}
	cleaned := path.Clean("/" + slashed)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" || rel == "." || strings.HasPrefix(rel, "..") {
		return "", errors.New("invalid object key")
	}
	full := filepath.Join(d.objects, filepath.FromSlash(rel))
	if full != d.objects && !strings.HasPrefix(full, d.objects+string(filepath.Separator)) {
		return "", errors.New("object key escapes storage root")
	}
	return full, nil
}

func (d *DiskStore) uploadDir(uploadID string) (string, error) {
	if uploadID == "" || strings.ContainsAny(uploadID, `/\.`) || strings.ContainsRune(uploadID, 0) {
		return "", errors.New("invalid upload id")
	}
	return filepath.Join(d.multipart, uploadID), nil
}

func (d *DiskStore) EnsureBucket(_ context.Context, _ []string) error {
	for _, dir := range []string{d.objects, d.multipart, d.tmp} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (d *DiskStore) Ping(_ context.Context) error {
	st, err := os.Stat(d.objects)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("objects path is not a directory")
	}
	return nil
}

func (d *DiskStore) sign(fields ...string) string {
	m := hmac.New(sha256.New, d.secret)
	for _, f := range fields {
		m.Write([]byte(f))
		m.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (d *DiskStore) verify(sig string, fields ...string) bool {
	want := d.sign(fields...)
	return hmac.Equal([]byte(sig), []byte(want))
}

func (d *DiskStore) PresignPut(_ context.Context, key, contentType string, size int64, ttl time.Duration) (string, error) {
	if _, err := d.keyPath(key); err != nil {
		return "", err
	}
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	sz := strconv.FormatInt(size, 10)
	q := url.Values{
		"key":  {key},
		"ct":   {contentType},
		"size": {sz},
		"exp":  {exp},
		"sig":  {d.sign("put", key, contentType, sz, exp)},
	}
	return d.publicURL + "/_blob/put?" + q.Encode(), nil
}

func (d *DiskStore) CreateMultipart(_ context.Context, key, _ string) (string, error) {
	if _, err := d.keyPath(key); err != nil {
		return "", err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b[:])
	dir, err := d.uploadDir(id)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return id, nil
}

func (d *DiskStore) PresignPart(_ context.Context, key, uploadID string, part int32, ttl time.Duration) (string, error) {
	if _, err := d.keyPath(key); err != nil {
		return "", err
	}
	if _, err := d.uploadDir(uploadID); err != nil {
		return "", err
	}
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	pn := strconv.FormatInt(int64(part), 10)
	q := url.Values{
		"key":    {key},
		"upload": {uploadID},
		"part":   {pn},
		"exp":    {exp},
		"sig":    {d.sign("part", key, uploadID, pn, exp)},
	}
	return d.publicURL + "/_blob/part?" + q.Encode(), nil
}

func (d *DiskStore) writePart(uploadID string, part int32, r io.Reader) (string, error) {
	if part < 1 {
		return "", errors.New("part number must be >= 1")
	}
	dir, err := d.uploadDir(uploadID)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(d.tmp, "part-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := md5.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), r); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	etag := `"` + hex.EncodeToString(h.Sum(nil)) + `"`
	dst := filepath.Join(dir, fmt.Sprintf("part-%05d", part))
	if err := os.Rename(tmpName, dst); err != nil {
		return "", err
	}
	_ = os.WriteFile(dst+".etag", []byte(etag), 0o644)
	return etag, nil
}

func (d *DiskStore) UploadPart(_ context.Context, _, uploadID string, part int32, body []byte) (string, error) {
	return d.writePart(uploadID, part, strings.NewReader(string(body)))
}

func (d *DiskStore) ListParts(_ context.Context, _, uploadID string) ([]Part, error) {
	dir, err := d.uploadDir(uploadID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Part
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "part-") || strings.HasSuffix(name, ".etag") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(name, "part-"))
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		etagBytes, _ := os.ReadFile(filepath.Join(dir, name+".etag"))
		etag := strings.TrimSpace(string(etagBytes))
		if etag == "" {
			etag = fmt.Sprintf(`"%d-%d"`, n, info.Size())
		}
		out = append(out, Part{Number: int32(n), ETag: etag, Size: info.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

func (d *DiskStore) CompleteMultipart(_ context.Context, key, uploadID string, parts []Part) error {
	dst, err := d.keyPath(key)
	if err != nil {
		return err
	}
	dir, err := d.uploadDir(uploadID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	sorted := append([]Part(nil), parts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Number < sorted[j].Number })
	tmp, err := os.CreateTemp(d.tmp, "obj-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	for _, p := range sorted {
		pf, err := os.Open(filepath.Join(dir, fmt.Sprintf("part-%05d", p.Number)))
		if err != nil {
			_ = tmp.Close()
			return err
		}
		_, cerr := io.Copy(tmp, pf)
		_ = pf.Close()
		if cerr != nil {
			_ = tmp.Close()
			return cerr
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	return nil
}

func (d *DiskStore) AbortMultipart(_ context.Context, _, uploadID string) error {
	dir, err := d.uploadDir(uploadID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (d *DiskStore) Size(_ context.Context, key string) (int64, error) {
	p, err := d.readKeyPath(key)
	if err != nil {
		return 0, err
	}
	st, err := os.Stat(p)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

func (d *DiskStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	p, err := d.readKeyPath(key)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

type limitedReadCloser struct {
	io.Reader
	io.Closer
}

func (d *DiskStore) OpenRange(_ context.Context, key, rng string) (*Ranged, error) {
	p, err := d.readKeyPath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	total := st.Size()
	if rng == "" || !strings.HasPrefix(rng, "bytes=") {
		return &Ranged{Body: f, Length: total}, nil
	}
	spec := strings.TrimPrefix(rng, "bytes=")
	if i := strings.IndexByte(spec, ','); i >= 0 {
		spec = spec[:i]
	}
	startStr, endStr, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return &Ranged{Body: f, Length: total}, nil
	}
	var start, end int64
	if startStr == "" {
		suffix, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || suffix <= 0 {
			_ = f.Close()
			return nil, errors.New("invalid byte range")
		}
		start = total - suffix
		if start < 0 {
			start = 0
		}
		end = total - 1
	} else {
		start, err = strconv.ParseInt(startStr, 10, 64)
		if err != nil || start < 0 || start >= total {
			_ = f.Close()
			return nil, errors.New("range not satisfiable")
		}
		if endStr == "" {
			end = total - 1
		} else {
			end, err = strconv.ParseInt(endStr, 10, 64)
			if err != nil || end < start {
				_ = f.Close()
				return nil, errors.New("invalid byte range")
			}
			if end >= total {
				end = total - 1
			}
		}
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	length := end - start + 1
	return &Ranged{
		Body:         limitedReadCloser{Reader: io.LimitReader(f, length), Closer: f},
		Length:       length,
		ContentRange: fmt.Sprintf("bytes %d-%d/%d", start, end, total),
	}, nil
}

func (d *DiskStore) PresignGet(_ context.Context, key, filename, contentType, disposition string, ttl time.Duration) (string, error) {
	if _, err := d.readKeyPath(key); err != nil {
		return "", err
	}
	ct := safeInlineType(contentType, disposition)
	cd := ContentDisposition(disposition, filename)
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	q := url.Values{
		"key": {key},
		"ct":  {ct},
		"cd":  {cd},
		"exp": {exp},
		"sig": {d.sign("get", key, ct, cd, exp)},
	}
	return d.publicURL + "/_blob/get?" + q.Encode(), nil
}

func (d *DiskStore) writeAtomic(key string, r io.Reader) error {
	dst, err := d.keyPath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(d.tmp, "obj-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}

func (d *DiskStore) PutSmall(_ context.Context, key, _ string, body []byte) error {
	return d.writeAtomic(key, strings.NewReader(string(body)))
}

func (d *DiskStore) PutReader(_ context.Context, key, _ string, body io.ReadSeeker, _ int64) error {
	return d.writeAtomic(key, body)
}

func (d *DiskStore) Copy(_ context.Context, src, dst string, _ int64) error {
	sp, err := d.keyPath(src)
	if err != nil {
		return err
	}
	f, err := os.Open(sp)
	if err != nil {
		return err
	}
	defer f.Close()
	return d.writeAtomic(dst, f)
}

func (d *DiskStore) Delete(_ context.Context, key string) error {
	p, err := d.keyPath(key)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// HTTPHandler serves signed /_blob/put, /_blob/part, and /_blob/get requests.
func (d *DiskStore) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, PUT, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "*")
			w.Header().Set("Access-Control-Expose-Headers", "ETag, Content-Range, Content-Length, Accept-Ranges")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		q := r.URL.Query()
		expStr := q.Get("exp")
		exp, err := strconv.ParseInt(expStr, 10, 64)
		if err != nil || time.Now().Unix() > exp {
			http.Error(w, "signed URL expired", http.StatusForbidden)
			return
		}
		sig := q.Get("sig")
		key := q.Get("key")

		switch path.Base(r.URL.Path) {
		case "put":
			if r.Method != http.MethodPut {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			ct, szStr := q.Get("ct"), q.Get("size")
			if !d.verify(sig, "put", key, ct, szStr, expStr) {
				http.Error(w, "invalid signature", http.StatusForbidden)
				return
			}
			h := md5.New()
			if err := d.writeAtomic(key, io.TeeReader(r.Body, h)); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("ETag", `"`+hex.EncodeToString(h.Sum(nil))+`"`)
			w.WriteHeader(http.StatusOK)

		case "part":
			if r.Method != http.MethodPut {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			uploadID, pnStr := q.Get("upload"), q.Get("part")
			if !d.verify(sig, "part", key, uploadID, pnStr, expStr) {
				http.Error(w, "invalid signature", http.StatusForbidden)
				return
			}
			pn, err := strconv.ParseInt(pnStr, 10, 32)
			if err != nil || pn < 1 {
				http.Error(w, "invalid part", http.StatusBadRequest)
				return
			}
			etag, err := d.writePart(uploadID, int32(pn), r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusOK)

		case "get":
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			ct, cd := q.Get("ct"), q.Get("cd")
			if !d.verify(sig, "get", key, ct, cd, expStr) {
				http.Error(w, "invalid signature", http.StatusForbidden)
				return
			}
			p, err := d.readKeyPath(key)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			f, err := os.Open(p)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			if cd != "" {
				w.Header().Set("Content-Disposition", cd)
			}
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Accept-Ranges", "bytes")
			http.ServeContent(w, r, "", st.ModTime(), f)

		default:
			http.NotFound(w, r)
		}
	})
}
