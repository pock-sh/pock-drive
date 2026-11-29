package core

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A version whose file is refused stays refused for dbFailTTL without
// being fetched and checked again, so a hostile file costs its check once,
// not once per read (each read holds a slot through it).
func TestDBCacheRemembersRefusedVersions(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := &dbCache{dir: t.TempDir(), max: 1 << 20, m: map[uuid.UUID]*dbCacheEntry{}, now: func() time.Time { return now }}
	ctx := context.Background()
	loads := 0
	refuse := func(err error) func(context.Context, string) error {
		return func(context.Context, string) error { loads++; return err }
	}

	id := uuid.New()
	bad := errf(ErrDatabaseTooLarge, "the database is over the size limit")
	for i := 0; i < 3; i++ {
		if _, _, err := c.get(ctx, id, refuse(bad)); !errors.Is(err, bad) {
			t.Fatalf("get %d: %v, want the refusal", i, err)
		}
	}
	if loads != 1 {
		t.Fatalf("a refused version was loaded %d times, want 1", loads)
	}
	now = now.Add(dbFailTTL + time.Second)
	if _, _, err := c.get(ctx, id, refuse(bad)); !errors.Is(err, bad) || loads != 2 {
		t.Fatalf("after the TTL: %v, %d loads; want it checked again", err, loads)
	}

	// Not (surely) the file's fault: the blob store failing, a check that
	// ran out of time (a busy pod), the caller going away. Each is tried
	// again.
	for name, tc := range map[string]struct {
		err    error
		cancel bool
	}{
		"blob error":  {err: errors.New("s3: connection reset")},
		"timed out":   {err: errf(ErrStatementTimeout, "the operation ran out of time")},
		"caller gone": {err: errf(ErrStatementTimeout, "the operation ran out of time"), cancel: true},
	} {
		id, loads = uuid.New(), 0
		cctx, cancel := context.WithCancel(ctx)
		if tc.cancel {
			cancel()
		}
		for i := 0; i < 2; i++ {
			_, _, _ = c.get(cctx, id, refuse(tc.err))
		}
		cancel()
		if loads != 2 {
			t.Errorf("%s: loaded %d times, want 2 (not remembered)", name, loads)
		}
	}

	// A good load after an expired refusal is cached as usual.
	id = uuid.New()
	ok := func(_ context.Context, dst string) error { loads++; return os.WriteFile(dst, []byte("x"), 0o600) }
	loads = 0
	for i := 0; i < 2; i++ {
		_, done, err := c.get(ctx, id, ok)
		if err != nil {
			t.Fatal(err)
		}
		done()
	}
	if loads != 1 {
		t.Fatalf("a good version was loaded %d times, want 1", loads)
	}
}

// The remembered set is bounded.
func TestDBCacheFailuresBounded(t *testing.T) {
	c := &dbCache{dir: t.TempDir(), max: 1 << 20, m: map[uuid.UUID]*dbCacheEntry{}}
	bad := errf(ErrDatabaseTooLarge, "too large")
	for i := 0; i < dbFailMax*3; i++ {
		_, _, _ = c.get(context.Background(), uuid.New(), func(context.Context, string) error { return bad })
	}
	if len(c.failed) > dbFailMax {
		t.Fatalf("%d refusals remembered, cap %d", len(c.failed), dbFailMax)
	}
}
