package site

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type moduleLeaseRepository struct {
	memoryDocumentRepository
	loadFault string
}

func (r *moduleLeaseRepository) Load(ctx context.Context) ([]byte, bool, error) {
	switch r.loadFault {
	case "error":
		return nil, false, errModuleLeaseRepository
	case "missing":
		return nil, false, nil
	case "corrupt":
		return []byte("{}"), true, nil
	}
	return r.memoryDocumentRepository.Load(ctx)
}

var errModuleLeaseRepository = errors.New("module lease repository fixture failure")

func moduleLeaseManagers(t *testing.T) (*moduleLeaseRepository, *Manager, *Manager) {
	t.Helper()
	repository := &moduleLeaseRepository{}
	first, err := NewManagerWithRepository(t.Context(), repository, "", DefaultSettings("Lease fixture", "Initial settings"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewManagerWithRepository(t.Context(), repository, "", DefaultSettings("Ignored bootstrap", "Ignored bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	return repository, first, second
}

func moduleLeaseApply(t *testing.T, manager *Manager, action string, before SettingsSnapshot, settings Settings) (SettingsSnapshot, error) {
	t.Helper()
	switch action {
	case "reset":
		return manager.Reset(before.Revision)
	case "import":
		payload, err := encodeDocument(document{Schema: documentSchema, Kind: documentKind, Revision: settingsRevision(settings), UpdatedAt: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), Settings: settings})
		if err != nil {
			t.Fatal(err)
		}
		got, fields, err := manager.Import(bytes.NewReader(payload), before.Revision)
		if len(fields) != 0 {
			t.Fatal("unexpected import validation fields", fields)
		}
		return got, err
	default:
		got, fields, err := manager.Save(before.Revision, settings)
		if len(fields) != 0 {
			t.Fatal("unexpected save validation fields", fields)
		}
		return got, err
	}
}

func TestModuleLeaseConflictRefreshRevokesCommittedModules(t *testing.T) {
	for _, action := range []string{"save", "import", "reset"} {
		for _, disabled := range []string{"ai", "analytics", "both"} {
			t.Run(action+"/"+disabled, func(t *testing.T) {
				repository, first, second := moduleLeaseManagers(t)
				leases, consumers := map[string]context.Context{}, map[string]context.Context{}
				for _, id := range []string{"ai", "analytics", "comments"} {
					lease, enabled := second.ModuleContext(id)
					if !enabled || lease == nil || lease.Err() != nil {
						t.Fatal("initial module unavailable", id)
					}
					consumer, cancel := context.WithCancel(t.Context())
					stop := context.AfterFunc(lease, cancel)
					t.Cleanup(func() { stop(); cancel() })
					leases[id], consumers[id] = lease, consumer
				}
				stale := second.Snapshot()
				remote := first.Snapshot()
				remote.Settings.Modules = map[string]bool{}
				for _, id := range []string{"ai", "analytics"} {
					if disabled == id || disabled == "both" {
						remote.Settings.Modules[id] = false
					}
				}
				committed, fields, err := first.Save(remote.Revision, remote.Settings)
				if err != nil || len(fields) != 0 {
					t.Fatal("remote commit failed", fields, err)
				}
				persisted := append([]byte(nil), repository.payload...)
				candidate := stale.Settings
				candidate.Identity.Title = "Losing edit must not publish"
				got, err := moduleLeaseApply(t, second, action, stale, candidate)
				if !errors.Is(err, ErrRevisionConflict) || got.Revision != committed.Revision || !reflect.DeepEqual(got.Settings, committed.Settings) {
					t.Fatal("conflict did not publish committed settings", got.Revision, committed.Revision, err)
				}
				if !bytes.Equal(persisted, repository.payload) {
					t.Fatal("losing request rewrote repository")
				}
				for id, lease := range leases {
					current, enabled := second.ModuleContext(id)
					if id != "comments" && (disabled == id || disabled == "both") {
						if enabled || current != nil || !errors.Is(lease.Err(), context.Canceled) {
							t.Error("published disable left old lease active", id, enabled, lease.Err())
						}
						select {
						case <-consumers[id].Done():
						case <-time.After(200 * time.Millisecond):
							t.Error("consumer did not receive committed disable", id)
						}
					} else if !enabled || current != lease || lease.Err() != nil || consumers[id].Err() != nil {
						t.Error("unrelated module lease changed", id)
					}
				}
				// Re-enabling issues a fresh generation. Work admitted before the
				// disable must stay cancelled even after a later successful save.
				reenabled := second.Snapshot()
				for id := range reenabled.Settings.Modules {
					reenabled.Settings.Modules[id] = true
				}
				if _, fields, err := second.Save(reenabled.Revision, reenabled.Settings); err != nil || len(fields) != 0 {
					t.Fatal(fields, err)
				}
				for _, id := range []string{"ai", "analytics"} {
					if disabled != id && disabled != "both" {
						continue
					}
					fresh, enabled := second.ModuleContext(id)
					if !enabled || fresh == nil || fresh == leases[id] || fresh.Err() != nil || leases[id].Err() == nil {
						t.Error("reenable reused a pre-disable generation", id)
					}
				}
			})
		}
	}
}

func TestModuleLeaseConflictRefreshPreservesEnabledGeneration(t *testing.T) {
	for _, action := range []string{"save", "import", "reset"} {
		for _, explicit := range []bool{false, true} {
			name := "default-enabled"
			if explicit {
				name = "explicit-enabled"
			}
			t.Run(action+"/"+name, func(t *testing.T) {
				_, first, second := moduleLeaseManagers(t)
				lease, _ := second.ModuleContext("ai")
				stale := second.Snapshot()
				remote := first.Snapshot()
				remote.Settings.Identity.Title = "Committed unrelated change"
				if explicit {
					remote.Settings.Modules = map[string]bool{"ai": true}
				}
				committed, fields, err := first.Save(remote.Revision, remote.Settings)
				if err != nil || len(fields) != 0 {
					t.Fatal(fields, err)
				}
				candidate := stale.Settings
				candidate.Modules = map[string]bool{"ai": false}
				got, err := moduleLeaseApply(t, second, action, stale, candidate)
				current, enabled := second.ModuleContext("ai")
				if !errors.Is(err, ErrRevisionConflict) || got.Revision != committed.Revision || !enabled || current != lease || lease.Err() != nil {
					t.Fatal("losing edit revoked enabled committed policy", err, enabled, lease.Err())
				}
			})
		}
	}
}

func TestModuleLeaseFailedRefreshPreservesPublishedGeneration(t *testing.T) {
	for _, action := range []string{"save", "import", "reset"} {
		for _, fault := range []string{"cas-error", "reload-error", "reload-missing", "reload-corrupt"} {
			t.Run(action+"/"+fault, func(t *testing.T) {
				repository, first, second := moduleLeaseManagers(t)
				lease, _ := second.ModuleContext("ai")
				before := second.Snapshot()
				remote := first.Snapshot()
				remote.Settings.Modules = map[string]bool{"ai": false}
				if _, fields, err := first.Save(remote.Revision, remote.Settings); err != nil || len(fields) != 0 {
					t.Fatal(fields, err)
				}
				switch fault {
				case "cas-error":
					repository.saveErr = errModuleLeaseRepository
				case "reload-error":
					repository.loadFault = "error"
				case "reload-missing":
					repository.loadFault = "missing"
				case "reload-corrupt":
					repository.loadFault = "corrupt"
				}
				candidate := before.Settings
				candidate.Identity.Title = "Rejected candidate"
				_, err := moduleLeaseApply(t, second, action, before, candidate)
				current, enabled := second.ModuleContext("ai")
				if err == nil || errors.Is(err, ErrRevisionConflict) || !reflect.DeepEqual(before, second.Snapshot()) || !enabled || current != lease || lease.Err() != nil {
					t.Fatal("failed publication changed local generation", err, enabled, lease.Err())
				}
			})
		}
	}
}
