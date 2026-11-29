package core

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestTooHeavy(t *testing.T) {
	live := context.Background()
	gone, cancel := context.WithCancel(live)
	cancel()
	cancelled := fmt.Errorf("query: %w", &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"})
	other := &pgconn.PgError{Code: "23505"}
	for _, c := range []struct {
		name   string
		parent context.Context
		err    error
		busy   bool
	}{
		{"statement timeout", live, cancelled, true},
		{"budget spent", live, fmt.Errorf("begin: %w", context.DeadlineExceeded), true},
		{"caller went away", gone, cancelled, false},
		{"another database error", live, other, false},
		{"no error", live, nil, false},
	} {
		got := tooHeavy(c.parent, c.err)
		if errors.Is(got, ErrBusy) != c.busy {
			t.Errorf("%s: got %v, busy = %v", c.name, got, c.busy)
		}
		if !c.busy && got != c.err {
			t.Errorf("%s: the error changed: %v", c.name, got)
		}
	}
}
