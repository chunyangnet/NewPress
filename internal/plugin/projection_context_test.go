package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestPluginReadContextWait(t *testing.T) {
	for _, operation := range []string{"list", "data", "active-lease", "installed-lease", "epoch", "configuration", "subscriptions", "claim-scopes"} {
		for _, phase := range []string{"before", "waiting", "deadline"} {
			t.Run(operation+"/"+phase, func(t *testing.T) {
				m, manifest := taskControlFixture(t, &testTaskControls{}, nil)
				configureTaskControlFixture(t, m, manifest.Slug)
				var generation uint64
				if err := m.WithData(manifest.Slug, true, 0, func(_ string, g uint64) error { generation = g; return nil }); err != nil {
					t.Fatal(err)
				}
				called := false
				read := func(ctx context.Context) error {
					switch operation {
					case "list":
						items, err := m.ListContext(ctx)
						if err != nil && items != nil {
							t.Error("failed list exposed a partial projection")
						}
						return err
					case "data":
						return m.WithDataContext(ctx, manifest.Slug, true, generation, func(string, uint64) error { called = true; return nil })
					case "active-lease", "installed-lease":
						acquire := m.ActiveContextFor
						if operation == "installed-lease" {
							acquire = m.InstalledContextFor
						}
						lease, err := acquire(ctx, manifest.Slug, generation)
						if err != nil && lease != nil {
							t.Error("failed acquisition exposed a lease")
						}
						return err
					case "epoch":
						epoch, err := m.CurrentTaskEpochContext(ctx, manifest.Slug)
						if err != nil && epoch != (TaskEpoch{}) {
							t.Error("failed read exposed authorization")
						}
						return err
					case "configuration":
						manifest, config, status, err := m.ConfigurationContext(ctx, manifest.Slug)
						if err != nil && (!reflect.DeepEqual(manifest, Manifest{}) || !reflect.DeepEqual(config, Configuration{}) || !reflect.DeepEqual(status, ExecutionStatus{})) {
							t.Error("failed read exposed configuration")
						}
						return err
					case "subscriptions":
						// Exercise local discovery, which must acquire the lifecycle lock.
						saved := m.taskControls
						m.taskControls = nil
						defer func() { m.taskControls = saved }()
						items, err := m.TaskSubscriptions(ctx)
						if err != nil && items != nil {
							t.Error("failed read exposed subscriptions")
						}
						return err
					default:
						items, err := m.taskClaimScopes(ctx)
						if err != nil && items != nil {
							t.Error("failed read exposed claim scopes")
						}
						return err
					}
				}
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
				m.mu.Lock()
				locked := true
				defer func() {
					if locked {
						m.mu.Unlock()
					}
				}()
				done := make(chan error, 1)
				go func() { done <- read(ctx) }()
				if phase == "waiting" {
					select {
					case err := <-done:
						t.Fatalf("read escaped held lock: %v", err)
					case <-time.After(25 * time.Millisecond):
					}
					cancel()
				}
				select {
				case err := <-done:
					if !errors.Is(err, want) || called {
						t.Fatalf("cancelled admission: %v, callback=%v", err, called)
					}
				case <-time.After(time.Second):
					t.Fatal("cancelled reader waited for lifecycle owner")
				}
				m.mu.Unlock()
				locked = false
				if err := read(t.Context()); err != nil {
					t.Fatal("retry failed", err)
				}
			})
		}
	}
}

func TestPluginDataContextPreservesCommittedResult(t *testing.T) {
	m := NewManager(t.TempDir())
	if err := m.InstallBundled(AIProMax); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var file string
	err := m.WithDataContext(ctx, AIProMax, false, 0, func(dir string, _ uint64) error {
		file = filepath.Join(dir, "committed.json")
		if err := WritePrivate(file, map[string]string{"state": "saved"}); err != nil {
			return err
		}
		cancel()
		return nil
	})
	if err != nil || ctx.Err() == nil {
		t.Fatal("successful callback was reported as uncommitted", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("commit missing", err)
	}
	if err := m.WithDataContext(t.Context(), AIProMax, false, 0, func(string, uint64) error { return nil }); err != nil {
		t.Fatal("lock leaked", err)
	}
}

func TestPluginLeaseAcquisitionDoesNotOwnSharedLifetime(t *testing.T) {
	m := NewManager(t.TempDir())
	if err := m.InstallBundled(AIProMax); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled(AIProMax, true); err != nil {
		t.Fatal(err)
	}
	var generation uint64
	if err := m.WithData(AIProMax, true, 0, func(_ string, g uint64) error { generation = g; return nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lease, err := m.ActiveContextFor(ctx, AIProMax, generation)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	other, err := m.InstalledContextFor(t.Context(), AIProMax, generation)
	if err != nil || lease != other || lease.Err() != nil {
		t.Fatal("request revoked shared lease", err)
	}
	if err := m.SetEnabled(AIProMax, false); err != nil {
		t.Fatal(err)
	}
	if lease.Err() == nil {
		t.Fatal("disable did not revoke installation")
	}
	if _, err := m.ActiveContextFor(t.Context(), AIProMax, generation); !errors.Is(err, ErrInactive) {
		t.Fatal("stale lease was reacquired", err)
	}
}

type projectionTaskControls struct {
	TaskControlStore
	load func(context.Context, string) (TaskControl, bool, error)
}

func (s projectionTaskControls) LoadTaskControl(ctx context.Context, slug string) (TaskControl, bool, error) {
	return s.load(ctx, slug)
}

type projectionContextKey struct{}

func TestPluginSharedProjectionContext(t *testing.T) {
	for _, operation := range []string{"list", "epoch", "configuration"} {
		for _, phase := range []string{"cancel", "deadline", "late-success"} {
			t.Run(operation+"/"+phase, func(t *testing.T) {
				store := &testTaskControls{}
				m, manifest := taskControlFixture(t, store, nil)
				configureTaskControlFixture(t, m, manifest.Slug)
				if err := m.InstallBundled(AIProMax); err != nil {
					t.Fatal(err)
				} // An earlier list entry must also be discarded.
				captured := sharedControl(t, store, manifest.Slug)
				parent := context.WithValue(t.Context(), projectionContextKey{}, "caller")
				ctx, cancel := context.WithCancel(parent)
				want := context.Canceled
				if phase == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(parent, 75*time.Millisecond)
					want = context.DeadlineExceeded
				}
				defer cancel()
				entered := make(chan context.Context, 1)
				m.taskControls = projectionTaskControls{store, func(bound context.Context, slug string) (TaskControl, bool, error) {
					entered <- bound
					<-bound.Done()
					if phase == "late-success" {
						return captured, true, nil
					}
					return TaskControl{}, false, bound.Err()
				}}
				read := func(ctx context.Context) error {
					switch operation {
					case "list":
						items, err := m.ListContext(ctx)
						if err != nil && items != nil {
							t.Error("shared failure returned partial list")
						}
						return err
					case "epoch":
						epoch, err := m.CurrentTaskEpochContext(ctx, manifest.Slug)
						if err != nil && epoch != (TaskEpoch{}) {
							t.Error("cancelled read retained epoch")
						}
						return err
					default:
						manifest, config, status, err := m.ConfigurationContext(ctx, manifest.Slug)
						if err != nil && (!reflect.DeepEqual(manifest, Manifest{}) || !reflect.DeepEqual(config, Configuration{}) || !reflect.DeepEqual(status, ExecutionStatus{})) {
							t.Error("cancelled read retained configuration")
						}
						return err
					}
				}
				done := make(chan error, 1)
				go func() { done <- read(ctx) }()
				select {
				case bound := <-entered:
					deadline, ok := bound.Deadline()
					if bound.Value(projectionContextKey{}) != "caller" || !ok || time.Until(deadline) > 5*time.Second {
						t.Error("caller values or five-second budget lost")
					}
					if expected, ok := ctx.Deadline(); ok && !deadline.Equal(expected) {
						t.Error("shorter caller deadline lost")
					}
				case <-time.After(time.Second):
					t.Fatal("shared read did not start")
				}
				if phase != "deadline" {
					cancel()
				}
				select {
				case err := <-done:
					if !errors.Is(err, want) {
						t.Fatal("shared read lost cancellation", err)
					}
				case <-time.After(time.Second):
					t.Fatal("shared authority ignored caller cancellation")
				}
				m.taskControls = store
				if err := read(t.Context()); err != nil {
					t.Fatal("shared retry failed", err)
				}
			})
		}
	}
}
