package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

var cancellationInput = BusinessInput{Event: "content.render", Payload: json.RawMessage(`{"method":"content.get","id":1}`)}

func pluginExecutionStatus(t *testing.T, manager *Manager, slug string) ExecutionStatus {
	t.Helper()
	_, _, status, err := manager.Configuration(slug)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func healthyPluginRead(context.Context, int64) (any, error) {
	return map[string]int64{"id": 1}, nil
}

func TestBusinessCallerCancellationDoesNotTripCircuit(t *testing.T) {
	for _, mode := range []string{"cancel", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			manager, manifest, _ := configurationLimitFixture(t, 0)
			// Warm the compilation cache before exercising the caller's deadline.
			if _, err := manager.Dispatch(t.Context(), manifest.Slug, cancellationInput, healthyPluginRead); err != nil {
				t.Fatal(err)
			}
			for attempt := range 3 {
				ctx, cancel := context.WithCancel(t.Context())
				want := context.Canceled
				if mode == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 75*time.Millisecond)
					want = context.DeadlineExceeded
				}
				_, err := manager.Dispatch(ctx, manifest.Slug, cancellationInput, func(call context.Context, _ int64) (any, error) {
					if mode == "cancel" {
						cancel()
					}
					<-call.Done()
					return nil, call.Err()
				})
				cancel()
				if !errors.Is(err, want) {
					t.Fatalf("attempt %d: got %v, want %v", attempt, err, want)
				}
			}
			status := pluginExecutionStatus(t, manager, manifest.Slug)
			if status.Failures != 0 || status.Consecutive != 0 || !status.BlockedUntil.IsZero() || status.LastError != "" {
				t.Errorf("caller interruptions were counted as plugin failures: %+v", status)
			}
			if _, err := manager.Dispatch(t.Context(), manifest.Slug, cancellationInput, healthyPluginRead); err != nil {
				t.Errorf("healthy request after caller cancellation was rejected: %v", err)
			}
		})
	}
}

func TestBusinessCallerCancellationPreservesFailureStreak(t *testing.T) {
	manager, manifest, _ := configurationLimitFixture(t, 0)
	_, err := manager.Dispatch(t.Context(), manifest.Slug, cancellationInput, func(ctx context.Context, _ int64) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("sandbox timeout did not fail", err)
	}
	prior := pluginExecutionStatus(t, manager, manifest.Slug)
	if prior.Failures != 1 || prior.Consecutive != 1 {
		t.Fatalf("sandbox failure was not recorded: %+v", prior)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = manager.Dispatch(ctx, manifest.Slug, cancellationInput, func(call context.Context, _ int64) (any, error) {
		cancel()
		<-call.Done()
		return nil, call.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	after := pluginExecutionStatus(t, manager, manifest.Slug)
	if after.Calls != prior.Calls+1 || after.Failures != prior.Failures || after.Consecutive != prior.Consecutive || after.LastError != prior.LastError || !after.BlockedUntil.Equal(prior.BlockedUntil) {
		t.Fatalf("caller cancellation changed the failure history: prior=%+v after=%+v", prior, after)
	}
	if _, err = manager.Dispatch(t.Context(), manifest.Slug, cancellationInput, healthyPluginRead); err != nil {
		t.Fatal(err)
	}
	if status := pluginExecutionStatus(t, manager, manifest.Slug); status.Consecutive != 0 || status.LastError != "" || status.Failures != 1 {
		t.Fatalf("successful execution did not clear only the active failure streak: %+v", status)
	}
}

func TestBusinessSandboxTimeoutStillTripsCircuit(t *testing.T) {
	manager, manifest, _ := configurationLimitFixture(t, 0)
	for range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		_, err := manager.Dispatch(ctx, manifest.Slug, cancellationInput, func(call context.Context, _ int64) (any, error) {
			<-call.Done()
			// The local sandbox deadline fired first. A later caller cancellation
			// must not erase the plugin's own timeout from the failure history.
			cancel()
			return nil, call.Err()
		})
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
	status := pluginExecutionStatus(t, manager, manifest.Slug)
	if status.Failures != 3 || status.Consecutive != 3 || !status.BlockedUntil.After(time.Now()) {
		t.Fatalf("sandbox deadlines no longer trip the circuit: %+v", status)
	}
	called := false
	if _, err := manager.Dispatch(t.Context(), manifest.Slug, cancellationInput, func(context.Context, int64) (any, error) {
		called = true
		return nil, nil
	}); err == nil || called {
		t.Fatalf("cooldown admitted another execution: called=%v err=%v", called, err)
	}
}

func TestBusinessAlreadyCancelledContextDoesNotEnterRuntime(t *testing.T) {
	manager, manifest, _ := configurationLimitFixture(t, 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 16 {
		if _, err := manager.Dispatch(ctx, manifest.Slug, cancellationInput, healthyPluginRead); !errors.Is(err, context.Canceled) {
			t.Errorf("already cancelled caller returned %v", err)
		}
	}
	if status := pluginExecutionStatus(t, manager, manifest.Slug); status.Calls != 0 || status.Failures != 0 {
		t.Fatalf("already cancelled caller entered runtime: %+v", status)
	}
}

func TestBusinessAdmissionCancellationDoesNotWaitForLifecycleLock(t *testing.T) {
	manager, manifest, _ := businessFixture(t)
	before := pluginExecutionStatus(t, manager, manifest.Slug)
	manager.mu.Lock()
	locked := true
	defer func() {
		if locked {
			manager.mu.Unlock()
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := manager.Dispatch(ctx, manifest.Slug, cancellationInput, healthyPluginRead)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("dispatch escaped lifecycle lock: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("dispatch lost cancellation: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancelled dispatch remained blocked on lifecycle lock")
	}
	manager.mu.Unlock()
	locked = false
	after := pluginExecutionStatus(t, manager, manifest.Slug)
	if after.Calls != before.Calls || after.Failures != before.Failures || after.Consecutive != before.Consecutive {
		t.Fatalf("cancelled admission recorded execution: before=%+v after=%+v", before, after)
	}
}

func TestBusinessCompletionWhileLifecycleBusy(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		name := "caller cancelled"
		if replaced {
			name = "generation replaced"
		}
		t.Run(name, func(t *testing.T) {
			m, manifest, _ := configurationLimitFixture(t, 0)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				_, err := m.Dispatch(ctx, manifest.Slug, cancellationInput, func(call context.Context, _ int64) (any, error) {
					close(entered)
					<-call.Done()
					return nil, call.Err()
				})
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("dispatch ended before entering host callback: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("host callback did not start")
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			wantCalls, wantErr := uint64(1), context.Canceled
			if replaced {
				m.nextGeneration(manifest.Slug)
				wantCalls, wantErr = 0, ErrInactive
			} else {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, wantErr) {
					t.Fatalf("completion returned %v, want %v", err, wantErr)
				}
			case <-time.After(time.Second):
				t.Fatal("finished execution waited on the lifecycle lock")
			}
			if status := m.executionStatus(manifest.Slug); status.Calls != wantCalls || status.Failures != 0 {
				t.Fatalf("unexpected completion accounting: %+v", status)
			}
		})
	}
}

// Start a healthy call halfway through the third failing call. The fake clock
// lets the failure open the circuit before the healthy call completes.
func TestBusinessLateSuccessPreservesActiveCooldown(t *testing.T) {
	m, manifest, _ := configurationLimitFixture(t, 0)
	synctest.Test(t, func(t *testing.T) {
		slug := manifest.Slug
		if _, err := m.Dispatch(t.Context(), slug, cancellationInput, healthyPluginRead); err != nil {
			t.Fatal(err)
		}
		blockedRead := func(ctx context.Context, _ int64) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		for range 2 {
			if _, err := m.Dispatch(t.Context(), slug, cancellationInput, blockedRead); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("expected sandbox deadline", err)
			}
		}
		failure := make(chan error, 1)
		go func() {
			_, err := m.Dispatch(t.Context(), slug, cancellationInput, blockedRead)
			failure <- err
		}()
		synctest.Wait()
		time.Sleep(defaultCallTimeout / 2)
		release := make(chan struct{})
		success := make(chan error, 1)
		go func() {
			_, err := m.Dispatch(t.Context(), slug, cancellationInput, func(ctx context.Context, id int64) (any, error) {
				select {
				case <-release:
					return healthyPluginRead(ctx, id)
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
			success <- err
		}()
		lateFailure := make(chan error, 1)
		go func() {
			_, err := m.Dispatch(t.Context(), slug, cancellationInput, blockedRead)
			lateFailure <- err
		}()
		synctest.Wait()
		if err := <-failure; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("third sandbox deadline", err)
		}
		opened := pluginExecutionStatus(t, m, slug)
		close(release)
		if err := <-success; err != nil {
			t.Fatal("already running healthy call", err)
		}
		after := pluginExecutionStatus(t, m, slug)
		if opened.Consecutive != 3 || !opened.BlockedUntil.After(time.Now()) || !after.BlockedUntil.Equal(opened.BlockedUntil) || after.Consecutive != 3 || after.Calls != opened.Calls+1 || after.Failures != opened.Failures {
			t.Fatalf("late success changed the active cooldown: before=%+v after=%+v", opened, after)
		}
		if _, err := m.Dispatch(t.Context(), slug, cancellationInput, healthyPluginRead); err == nil {
			t.Fatal("new call admitted during cooldown")
		}
		if err := <-lateFailure; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("late sandbox deadline", err)
		}
		after = pluginExecutionStatus(t, m, slug)
		if !after.BlockedUntil.Equal(opened.BlockedUntil) || after.Consecutive != 3 || after.Calls != opened.Calls+2 || after.Failures != opened.Failures+1 {
			t.Fatalf("late failure changed the active cooldown or lost an execution: before=%+v after=%+v", opened, after)
		}
		time.Sleep(time.Until(opened.BlockedUntil))
		if _, err := m.Dispatch(t.Context(), slug, cancellationInput, healthyPluginRead); err != nil {
			t.Fatal("healthy call after cooldown", err)
		}
		if recovered := pluginExecutionStatus(t, m, slug); recovered.Consecutive != 0 || !recovered.BlockedUntil.IsZero() || recovered.Failures != 4 {
			t.Fatalf("plugin failed to recover after cooldown: %+v", recovered)
		}
	})
}
