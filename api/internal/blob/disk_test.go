package blob

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDiskStoreCoreAndSignedHTTP(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	secret := []byte("0123456789abcdef0123456789abcdef")

	var store *DiskStore
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		store.HTTPHandler().ServeHTTP(w, r)
	}))
	defer ts.Close()

	var err error
	store, err = NewDisk(DiskOptions{Dir: dir, PublicURL: ts.URL, Secret: secret})
	if err != nil {
		t.Fatalf("NewDisk: %v", err)
	}
	var _ Store = store

	if err := store.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	if err := store.PutSmall(ctx, "../escape.txt", "text/plain", []byte("no")); err == nil {
		t.Fatal("expected traversal key to fail")
	}

	payload := []byte("0123456789abcdefghij")
	if err := store.PutSmall(ctx, "blobs/a/file.txt", "text/plain", payload); err != nil {
		t.Fatalf("PutSmall: %v", err)
	}
	if sz, err := store.Size(ctx, "blobs/a/file.txt"); err != nil || sz != int64(len(payload)) {
		t.Fatalf("Size: %d %v", sz, err)
	}
	rc, err := store.Open(ctx, "blobs/a/file.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("Open got %q", got)
	}
	rng, err := store.OpenRange(ctx, "blobs/a/file.txt", "bytes=5-9")
	if err != nil || rng.Length != 5 || rng.ContentRange != "bytes 5-9/20" {
		t.Fatalf("OpenRange: %+v %v", rng, err)
	}
	rb, _ := io.ReadAll(rng.Body)
	_ = rng.Body.Close()
	if string(rb) != "56789" {
		t.Fatalf("range body: %q", rb)
	}
	if err := store.Copy(ctx, "blobs/a/file.txt", "blobs/b/copy.txt", int64(len(payload))); err != nil {
		t.Fatalf("Copy: %v", err)
	}

	putURL, err := store.PresignPut(ctx, "uploads/hello.txt", "text/plain", 11, time.Minute)
	if err != nil {
		t.Fatalf("PresignPut: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPut, putURL, bytes.NewReader([]byte("hello world")))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("ETag") == "" {
		t.Fatalf("PUT signed: %v %v", resp, err)
	}
	_ = resp.Body.Close()

	getURL, err := store.PresignGet(ctx, "uploads/hello.txt", "hello.txt", "text/plain", "inline", time.Minute)
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	greq, _ := http.NewRequest(http.MethodGet, getURL, nil)
	greq.Header.Set("Range", "bytes=6-10")
	gresp, err := http.DefaultClient.Do(greq)
	if err != nil || gresp.StatusCode != http.StatusPartialContent {
		t.Fatalf("GET range: %v %v", gresp, err)
	}
	gb, _ := io.ReadAll(gresp.Body)
	_ = gresp.Body.Close()
	if string(gb) != "world" {
		t.Fatalf("GET range body: %q", gb)
	}

	badResp, err := http.Get(getURL + "tamper")
	if err != nil || badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on tampered URL, got %v %v", badResp, err)
	}
	_ = badResp.Body.Close()

	uid, err := store.CreateMultipart(ctx, "uploads/multi.bin", "application/octet-stream")
	if err != nil {
		t.Fatalf("CreateMultipart: %v", err)
	}
	p1URL, _ := store.PresignPart(ctx, "uploads/multi.bin", uid, 1, time.Minute)
	p2URL, _ := store.PresignPart(ctx, "uploads/multi.bin", uid, 2, time.Minute)
	for _, item := range []struct{ u, body string }{{p1URL, "AAA"}, {p2URL, "BBBB"}} {
		pr, _ := http.NewRequest(http.MethodPut, item.u, bytes.NewReader([]byte(item.body)))
		res, err := http.DefaultClient.Do(pr)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("PUT part: %v %v", res, err)
		}
		_ = res.Body.Close()
	}
	parts, err := store.ListParts(ctx, "uploads/multi.bin", uid)
	if err != nil || len(parts) != 2 {
		t.Fatalf("ListParts: %+v %v", parts, err)
	}
	if err := store.CompleteMultipart(ctx, "uploads/multi.bin", uid, parts); err != nil {
		t.Fatalf("CompleteMultipart: %v", err)
	}
	mrc, _ := store.Open(ctx, "uploads/multi.bin")
	mb, _ := io.ReadAll(mrc)
	_ = mrc.Close()
	if string(mb) != "AAABBBB" {
		t.Fatalf("multipart body: %q", mb)
	}
	if err := store.Delete(ctx, "uploads/multi.bin"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}
