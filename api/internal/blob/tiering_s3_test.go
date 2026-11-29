package blob

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/smithy-go"
)

// fakeS3 answers 405 MethodNotAllowed the way S3 does for a key whose
// current version is a delete marker; copyOnly lets tagging and head succeed
// (an archived object) so the copy is what fails.
func fakeS3(t *testing.T, copyOnly bool) *S3Store {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if copyOnly && r.Header.Get("X-Amz-Copy-Source") == "" {
			switch r.Method {
			case http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
				return
			case http.MethodHead:
				w.Header().Set("X-Amz-Storage-Class", "GLACIER_IR")
				w.Header().Set("Content-Length", "10")
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMethodNotAllowed)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>MethodNotAllowed</Code>` +
				`<Message>The specified method is not allowed against this resource.</Message></Error>`))
		}
	}))
	t.Cleanup(srv.Close)
	s, err := New(context.Background(), Options{Endpoint: srv.URL, Region: "us-east-1", Bucket: "b",
		AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTieringDeleteMarkerIsNotFound(t *testing.T) {
	ctx := context.Background()
	tr := fakeS3(t, false).Tiering()
	check := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", name, err)
		}
	}
	check("Mark", tr.Mark(ctx, "objects/x", "archive"))
	check("Unmark", tr.Unmark(ctx, "objects/x"))
	_, err := tr.State(ctx, "objects/x", Mark{})
	check("State", err)
	check("Restore", tr.Restore(ctx, "objects/x", 7, "standard"))
	check("ToStandard", tr.ToStandard(ctx, "objects/x"))
	check("ToStandard copy", fakeS3(t, true).Tiering().ToStandard(ctx, "objects/x"))
}

func TestErrorCode(t *testing.T) {
	if got := ErrorCode(&smithy.GenericAPIError{Code: "AccessDenied"}); got != "AccessDenied" {
		t.Fatalf("api error: %s", got)
	}
	if got := ErrorCode(context.DeadlineExceeded); got != "timeout" {
		t.Fatalf("deadline: %s", got)
	}
	a, b := ErrorCode(errors.New("x")), ErrorCode(errors.New("y"))
	if a != b || a == "" {
		t.Fatalf("plain errors: %q %q", a, b)
	}
}
