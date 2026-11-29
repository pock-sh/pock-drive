package blob

import (
	"bytes"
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MemOptions configures an in-memory object store with HMAC-signed /_blob/*
// URLs and optional persistence callbacks (used for browser WASM + IndexedDB
// and lightweight tests).
type MemOptions struct {
	PublicURL string
	Secret    []byte
	OnPut     func(key string, data []byte)
	OnDelete  func(key string)
}

type MemStore struct {
	mu        sync.RWMutex
	objects   map[string][]byte
	multipart map[string]map[int32][]byte
	publicURL string
	secret    []byte
	onPut     func(key string, data []byte)
	onDelete  func(key string)
}

func NewMem(o MemOptions) *MemStore {
	return &MemStore{
		objects:   make(map[string][]byte),
		multipart: make(map[string]map[int32][]byte),
		publicURL: strings.TrimRight(o.PublicURL, "/"),
		secret:    append([]byte(nil), o.Secret...),
		onPut:     o.OnPut,
		onDelete:  o.OnDelete,
	}
}

// Seed hydrates an object into memory without firing OnPut (for restoring
// persisted blobs from IndexedDB on browser worker startup).
func (m *MemStore) Seed(key string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = append([]byte(nil), data...)
}

func (m *MemStore) sign(fields ...string) string {
	h := hmac.New(sha256.New, m.secret)
	for _, f := range fields {
		h.Write([]byte(f))
		h.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (m *MemStore) verify(sig string, fields ...string) bool {
	return hmac.Equal([]byte(sig), []byte(m.sign(fields...)))
}

func (m *MemStore) EnsureBucket(_ context.Context, _ []string) error { return nil }
func (m *MemStore) Ping(_ context.Context) error                     { return nil }

func (m *MemStore) PresignPut(_ context.Context, key, contentType string, size int64, ttl time.Duration) (string, error) {
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	szStr := strconv.FormatInt(size, 10)
	q := url.Values{
		"key":  {key},
		"ct":   {contentType},
		"size": {szStr},
		"exp":  {exp},
		"sig":  {m.sign("put", key, contentType, szStr, exp)},
	}
	return m.publicURL + "/_blob/put?" + q.Encode(), nil
}

func (m *MemStore) CreateMultipart(_ context.Context, _, _ string) (string, error) {
	var b [12]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	m.mu.Lock()
	m.multipart[id] = make(map[int32][]byte)
	m.mu.Unlock()
	return id, nil
}

func (m *MemStore) PresignPart(_ context.Context, key, uploadID string, part int32, ttl time.Duration) (string, error) {
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	pn := strconv.FormatInt(int64(part), 10)
	q := url.Values{
		"key":    {key},
		"upload": {uploadID},
		"part":   {pn},
		"exp":    {exp},
		"sig":    {m.sign("part", key, uploadID, pn, exp)},
	}
	return m.publicURL + "/_blob/part?" + q.Encode(), nil
}

func (m *MemStore) UploadPart(_ context.Context, _, uploadID string, part int32, body []byte) (string, error) {
	h := md5.Sum(body)
	etag := `"` + hex.EncodeToString(h[:]) + `"`
	m.mu.Lock()
	parts, ok := m.multipart[uploadID]
	if !ok {
		parts = make(map[int32][]byte)
		m.multipart[uploadID] = parts
	}
	parts[part] = append([]byte(nil), body...)
	m.mu.Unlock()
	return etag, nil
}

func (m *MemStore) ListParts(_ context.Context, _, uploadID string) ([]Part, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	parts := m.multipart[uploadID]
	nums := make([]int, 0, len(parts))
	for k := range parts {
		nums = append(nums, int(k))
	}
	sort.Ints(nums)
	out := make([]Part, 0, len(nums))
	for _, n := range nums {
		b := parts[int32(n)]
		h := md5.Sum(b)
		out = append(out, Part{Number: int32(n), ETag: `"` + hex.EncodeToString(h[:]) + `"`, Size: int64(len(b))})
	}
	return out, nil
}

func (m *MemStore) CompleteMultipart(_ context.Context, key, uploadID string, parts []Part) error {
	m.mu.Lock()
	up, ok := m.multipart[uploadID]
	if !ok {
		m.mu.Unlock()
		return errors.New("upload not found")
	}
	var buf bytes.Buffer
	for _, p := range parts {
		b, ok := up[p.Number]
		if !ok {
			m.mu.Unlock()
			return fmt.Errorf("missing part %d", p.Number)
		}
		buf.Write(b)
	}
	data := append([]byte(nil), buf.Bytes()...)
	m.objects[key] = data
	delete(m.multipart, uploadID)
	cb := m.onPut
	m.mu.Unlock()
	if cb != nil {
		cb(key, data)
	}
	return nil
}

func (m *MemStore) AbortMultipart(_ context.Context, _, uploadID string) error {
	m.mu.Lock()
	delete(m.multipart, uploadID)
	m.mu.Unlock()
	return nil
}

func (m *MemStore) Size(_ context.Context, key string) (int64, error) {
	m.mu.RLock()
	b, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return 0, os.ErrNotExist
	}
	return int64(len(b)), nil
}

func (m *MemStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.RLock()
	b, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (m *MemStore) OpenRange(_ context.Context, key, rng string) (*Ranged, error) {
	m.mu.RLock()
	b, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	total := int64(len(b))
	if rng == "" || !strings.HasPrefix(rng, "bytes=") {
		return &Ranged{Body: io.NopCloser(bytes.NewReader(b)), Length: total}, nil
	}
	spec := strings.TrimPrefix(rng, "bytes=")
	if i := strings.IndexByte(spec, ','); i >= 0 {
		spec = spec[:i]
	}
	startStr, endStr, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return &Ranged{Body: io.NopCloser(bytes.NewReader(b)), Length: total}, nil
	}
	var start, end int64
	if startStr == "" {
		suffix, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || suffix <= 0 {
			return nil, errors.New("invalid byte range")
		}
		start = max(0, total-suffix)
		end = total - 1
	} else {
		var err error
		start, err = strconv.ParseInt(startStr, 10, 64)
		if err != nil || start < 0 || start >= total {
			return nil, errors.New("range not satisfiable")
		}
		if endStr == "" {
			end = total - 1
		} else {
			end, err = strconv.ParseInt(endStr, 10, 64)
			if err != nil || end < start {
				return nil, errors.New("invalid byte range")
			}
			if end >= total {
				end = total - 1
			}
		}
	}
	slice := b[start : end+1]
	return &Ranged{
		Body:         io.NopCloser(bytes.NewReader(slice)),
		Length:       int64(len(slice)),
		ContentRange: fmt.Sprintf("bytes %d-%d/%d", start, end, total),
	}, nil
}

func (m *MemStore) PresignGet(_ context.Context, key, filename, contentType, disposition string, ttl time.Duration) (string, error) {
	ct := safeInlineType(contentType, disposition)
	cd := ContentDisposition(disposition, filename)
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	q := url.Values{
		"key": {key},
		"ct":  {ct},
		"cd":  {cd},
		"exp": {exp},
		"sig": {m.sign("get", key, ct, cd, exp)},
	}
	return m.publicURL + "/_blob/get?" + q.Encode(), nil
}

func (m *MemStore) PutSmall(_ context.Context, key, _ string, body []byte) error {
	cp := append([]byte(nil), body...)
	m.mu.Lock()
	m.objects[key] = cp
	cb := m.onPut
	m.mu.Unlock()
	if cb != nil {
		cb(key, cp)
	}
	return nil
}

func (m *MemStore) PutReader(ctx context.Context, key, ct string, body io.ReadSeeker, _ int64) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	return m.PutSmall(ctx, key, ct, b)
}

func (m *MemStore) Copy(ctx context.Context, src, dst string, _ int64) error {
	m.mu.RLock()
	b, ok := m.objects[src]
	m.mu.RUnlock()
	if !ok {
		return os.ErrNotExist
	}
	return m.PutSmall(ctx, dst, "", b)
}

func (m *MemStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.objects, key)
	cb := m.onDelete
	m.mu.Unlock()
	if cb != nil {
		cb(key)
	}
	return nil
}

func (m *MemStore) HTTPHandler() http.Handler {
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
			if !m.verify(sig, "put", key, ct, szStr, expStr) {
				http.Error(w, "invalid signature", http.StatusForbidden)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := m.PutSmall(r.Context(), key, ct, body); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h := md5.Sum(body)
			w.Header().Set("ETag", `"`+hex.EncodeToString(h[:])+`"`)
			w.WriteHeader(http.StatusOK)

		case "part":
			if r.Method != http.MethodPut {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			uploadID, pnStr := q.Get("upload"), q.Get("part")
			if !m.verify(sig, "part", key, uploadID, pnStr, expStr) {
				http.Error(w, "invalid signature", http.StatusForbidden)
				return
			}
			pn, err := strconv.ParseInt(pnStr, 10, 32)
			if err != nil || pn < 1 {
				http.Error(w, "invalid part", http.StatusBadRequest)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			etag, err := m.UploadPart(r.Context(), key, uploadID, int32(pn), body)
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
			if !m.verify(sig, "get", key, ct, cd, expStr) {
				http.Error(w, "invalid signature", http.StatusForbidden)
				return
			}
			m.mu.RLock()
			b, ok := m.objects[key]
			m.mu.RUnlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			if ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			if cd != "" {
				w.Header().Set("Content-Disposition", cd)
			}
			w.Header().Set("Accept-Ranges", "bytes")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))

		default:
			http.NotFound(w, r)
		}
	})
}
