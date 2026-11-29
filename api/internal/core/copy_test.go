package core

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

// The checks that need no database: who may ask, and a well-formed request.
func TestCopyAndRetargetRequests(t *testing.T) {
	s := &Service{}
	ctx := context.Background()
	id, to := uuid.New(), uuid.New()
	if _, err := s.CopyNode(ctx, Actor{}, id, CopyIn{ParentID: to}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("anonymous copy: %v", err)
	}
	if _, err := s.RetargetShortcut(ctx, Actor{}, id, to); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("anonymous retarget: %v", err)
	}
	a := Actor{User: &User{ID: uuid.New()}}
	for _, in := range []CopyIn{{ParentID: to, Conflict: "replace"}, {ParentID: to, Conflict: "new_version"}, {}} {
		if _, err := s.CopyNode(ctx, a, id, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("copy %+v: %v", in, err)
		}
	}
	if got := formatGiB(20 << 30); got != "20 GiB" {
		t.Fatal(got)
	}
}
