package updater

import (
	"context"
	"testing"
)

// A check while an update is under way leaves it be: it neither resets the
// phase the update shows nor races it with a check of its own.
func TestCheckLeavesAnUpdateUnderWay(t *testing.T) {
	for _, phase := range []string{"downloading", "applying", "restarting"} {
		m := NewManager(RuntimeConfig{Repo: "pock-sh/no-such-repo"}, nil, nil, nil)
		m.mu.Lock()
		m.applying = true
		m.status.Phase = phase
		m.status.StagedVersion = "v9.9.9"
		m.mu.Unlock()
		st, err := m.CheckNow(context.Background(), true)
		if err != nil {
			t.Fatalf("%s: check: %v", phase, err)
		}
		if st.Phase != phase || st.CheckedAt != "" {
			t.Fatalf("%s: the check reported phase %q, checked at %q", phase, st.Phase, st.CheckedAt)
		}
		if now := m.Snapshot(context.Background()); now.Phase != phase || now.StagedVersion != "v9.9.9" || now.LastError != "" {
			t.Fatalf("%s: after the check the update shows %+v", phase, now)
		}
	}
}
