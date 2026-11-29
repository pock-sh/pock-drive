package blob

import (
	"context"
	"time"
)

// Emulated is Tiering without a bucket that has storage classes (local, tests):
// it is stateless and derives everything from the drive's own Mark.
type Emulated struct{ RestoreAfter, TransitionAfter time.Duration }

func (Emulated) Mark(context.Context, string, string) error         { return nil }
func (Emulated) Unmark(context.Context, string) error               { return nil }
func (Emulated) Restore(context.Context, string, int, string) error { return nil }
func (Emulated) ToStandard(context.Context, string) error           { return nil }

func (e Emulated) State(_ context.Context, _ string, m Mark) (ObjectState, error) {
	st := ObjectState{Class: ClassStandard}
	if c := ClassFor(m.Tier); c != "" && elapsed(m.SetAt, e.TransitionAfter) {
		st.Class = c
	}
	if m.RestoreRequestedAt != nil {
		ready := m.RestoreRequestedAt.Add(e.RestoreAfter)
		if !elapsed(*m.RestoreRequestedAt, e.RestoreAfter) {
			st.Restoring = true
		} else {
			x := ready.Add(time.Duration(m.RestoreDays) * 24 * time.Hour)
			st.RestoreExpires = &x
		}
	}
	return st, nil
}

// elapsed reports whether d has passed since t. A zero d is "at once" whatever
// the clocks say: t comes from the database, whose clock can run a little
// ahead of this process.
func elapsed(t time.Time, d time.Duration) bool {
	return d <= 0 || !time.Now().Before(t.Add(d))
}
