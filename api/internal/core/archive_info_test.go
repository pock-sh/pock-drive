package core

import (
	"testing"
	"time"
)

// A restore that was asked for shows as "restoring" even while storage has
// not yet confirmed the move to deep archive: the person is waiting on the
// restore, and a second Restore button would only confuse.
func TestTierRowInfoRestoreBeforeArchiving(t *testing.T) {
	requested, ready := "requested", "ready"
	later := time.Now().Add(time.Hour)
	deep := "DEEP_ARCHIVE"

	cases := []struct {
		name string
		row  tierRow
		want string
	}{
		{"marked, not moved", tierRow{tier: TierDeep}, "archiving"},
		{"moved", tierRow{tier: TierDeep, confirmedClass: &deep}, "archived"},
		{"restore asked before the move is confirmed", tierRow{tier: TierDeep, restoreStatus: &requested}, "restoring"},
		{"restore asked after the move", tierRow{tier: TierDeep, confirmedClass: &deep, restoreStatus: &requested}, "restoring"},
		{"restored", tierRow{tier: TierDeep, confirmedClass: &deep, restoreStatus: &ready, restoreExpiresAt: &later}, "restored"},
	}
	for _, c := range cases {
		if got := c.row.info().State; got != c.want {
			t.Errorf("%s: state = %q, want %q", c.name, got, c.want)
		}
	}
}
