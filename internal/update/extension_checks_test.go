package update

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAdditionalCatalogsFollowCurrentPolicyIndependentlyOfCoreDiscovery(t *testing.T) {
	m := managerFixture(t)
	t.Setenv("NEWPRESS_UPDATE_CHECK_INTERVAL", "6h")
	// Missing private credentials prevent a core check, but extension sources
	// have their own trust configuration and must still be discovered.
	if err := writeJSON(filepath.Join(m.root, "source.json"), Source{Owner: "private", Repo: "core", Ref: "main", Manifest: "updates/stable.json"}); err != nil {
		t.Fatal(err)
	}
	var intervals []time.Duration
	check := func(ctx context.Context, interval time.Duration) { intervals = append(intervals, interval) }
	m.scheduledChecks(t.Context(), check)
	if len(intervals) != 1 || intervals[0] != 6*time.Hour {
		t.Fatal(intervals)
	}
	view, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := m.ConfigurePolicy(view.Policy.Revision, &Policy{AutoCheck: false, CheckIntervalMinutes: 15, ObservationSeconds: 2})
	if err != nil {
		t.Fatal(err)
	}
	m.scheduledChecks(t.Context(), check)
	if len(intervals) != 1 {
		t.Fatal("disabled policy still checked extensions")
	}
	if _, err = m.ConfigurePolicy(saved.Revision, &Policy{AutoCheck: true, CheckIntervalMinutes: 15, ObservationSeconds: 2}); err != nil {
		t.Fatal(err)
	}
	m.scheduledChecks(t.Context(), check)
	if len(intervals) != 2 || intervals[1] != 15*time.Minute {
		t.Fatal("new interval not applied", intervals)
	}
	if err := os.WriteFile(filepath.Join(m.root, "source.json"), []byte(`{"broken":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	m.scheduledChecks(t.Context(), check)
	if len(intervals) != 3 {
		t.Fatal("unreadable core source suppressed independent extension checks")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m.scheduledChecks(ctx, check)
	if len(intervals) != 3 {
		t.Fatal("shutdown started additional checks")
	}
	if err := os.WriteFile(filepath.Join(m.root, "policy.json"), []byte(`{"auto_check":true,"unknown":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	m.scheduledChecks(t.Context(), check)
	if len(intervals) != 3 {
		t.Fatal("invalid policy allowed checks")
	}
}
