package site

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestModuleContextForCancelsAcquisition(t *testing.T) {
	for _, phase := range []string{"before", "waiting", "deadline"} {
		t.Run(phase, func(t *testing.T) {
			_, manager, _ := moduleLeaseManagers(t)
			ctx, cancel := context.WithCancel(t.Context())
			want := context.Canceled
			if phase == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(t.Context(), 75*time.Millisecond)
				want = context.DeadlineExceeded
			}
			defer cancel()
			if phase == "before" {
				cancel()
			}
			manager.mu.Lock()
			locked := true
			defer func() {
				if locked {
					manager.mu.Unlock()
				}
			}()
			done := make(chan error, 1)
			go func() {
				lease, enabled, err := manager.ModuleContextFor(ctx, "ai")
				if lease != nil || enabled {
					t.Error("cancelled request acquired module lease")
				}
				done <- err
			}()
			if phase == "waiting" {
				select {
				case err := <-done:
					t.Fatalf("acquisition escaped held settings lock: %v", err)
				case <-time.After(25 * time.Millisecond):
				}
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatal("lost cancellation", err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled acquisition waited for settings owner")
			}
			manager.mu.Unlock()
			locked = false
			if lease, enabled, err := manager.ModuleContextFor(t.Context(), "ai"); err != nil || !enabled || lease.Err() != nil {
				t.Fatal("retry failed", err)
			}
		})
	}
}

func TestModuleContextForPreservesSharedLifetime(t *testing.T) {
	_, manager, _ := moduleLeaseManagers(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lease, enabled, err := manager.ModuleContextFor(ctx, "ai")
	if err != nil || !enabled {
		t.Fatal("module unavailable", err)
	}
	cancel()
	other, enabled, err := manager.ModuleContextFor(t.Context(), "ai")
	if err != nil || !enabled || other != lease || lease.Err() != nil {
		t.Fatal("request cancelled shared lifetime", err)
	}
	snapshot := manager.Snapshot()
	snapshot.Settings.Modules = map[string]bool{"ai": false}
	if _, fields, err := manager.Save(snapshot.Revision, snapshot.Settings); err != nil || len(fields) != 0 {
		t.Fatal(fields, err)
	}
	if lease.Err() == nil {
		t.Fatal("committed disable did not revoke module")
	}
	if lease, enabled, err := manager.ModuleContextFor(t.Context(), "ai"); err != nil || enabled || lease != nil {
		t.Fatal("disabled module reacquired", err)
	}
}
