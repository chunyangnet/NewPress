package aieditor

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAISettingsContextCancelsLockWait(t *testing.T) {
	for _, operation := range []string{"snapshot", "operations", "resolve", "resolve-image", "accounting", "balance", "save", "save-checked"} {
		for _, timing := range []string{"before", "waiting", "deadline"} {
			t.Run(operation+"/"+timing, func(t *testing.T) {
				store, err := NewSettingsStore("")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.Save(testSettings(store.Snapshot().Revision)); err != nil {
					t.Fatal(err)
				}
				before := store.Snapshot()
				input := store.Snapshot()
				input.Providers[0].APIKey = "cancelled-replacement"
				store.mu.Lock()
				var once sync.Once
				release := func() { once.Do(store.mu.Unlock) }
				defer release()
				ctx, cancel := context.WithCancel(t.Context())
				if timing == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 80*time.Millisecond)
				}
				defer cancel()
				if timing == "before" {
					cancel()
				}
				type outcome struct {
					err  error
					data bool
				}
				done := make(chan outcome, 1)
				checks := 0
				go func() {
					var got outcome
					switch operation {
					case "snapshot":
						v, err := store.SnapshotContext(ctx)
						got = outcome{err, v.Revision != "" || len(v.Providers) != 0}
					case "operations":
						v, err := store.OperationsContext(ctx)
						got = outcome{err, v.Enabled || v.RetentionDays != 0}
					case "resolve":
						v, err := store.ResolveContext(ctx, Connection{ProviderID: "main"}, true)
						got = outcome{err, v.APIKey != "" || v.Model != ""}
					case "resolve-image":
						v, err := store.ResolveImageContext(ctx, Connection{ProviderID: "main"})
						got = outcome{err, v.APIKey != "" || v.Model != ""}
					case "accounting":
						name, price, err := store.AccountingContext(ctx, "main", "model-b")
						got = outcome{err, name != "" || price != nil}
					case "balance":
						v, err := store.balanceProviderContext(ctx, "main")
						got = outcome{err, v.ID != "" || v.APIKey != ""}
					case "save":
						v, err := store.SaveContext(ctx, input)
						got = outcome{err, v.Revision != ""}
					case "save-checked":
						v, err := store.SaveCheckedContext(ctx, input, func() error { checks++; return nil })
						got = outcome{err, v.Revision != ""}
					}
					done <- got
				}()
				if timing != "before" {
					select {
					case <-done:
						t.Fatal("operation passed held writer")
					case <-time.After(20 * time.Millisecond):
					}
					if timing == "waiting" {
						cancel()
					}
				}
				select {
				case got := <-done:
					if !errors.Is(got.err, ctx.Err()) || got.err == nil || got.data || checks != 0 {
						t.Fatal("cancelled operation returned data or ran authority", got, checks)
					}
				case <-time.After(time.Second):
					t.Fatal("operation retained waiter after cancellation")
				}
				release()
				if got, err := store.SnapshotContext(t.Context()); err != nil || got.Revision != before.Revision {
					t.Fatal("waiter changed settings or retained lock", err)
				}
				if _, err := store.SaveContext(t.Context(), input); err != nil {
					t.Fatal("cancelled operation consumed revision or retained permit", err)
				}
			})
		}
	}
}

func TestAIBalanceContextCancelsSettingsRecheck(t *testing.T) {
	settings := balanceCancellationSettings(t)
	service := NewBalanceService()
	entered := make(chan struct{})
	var held, released sync.Once
	release := func() { released.Do(settings.mu.Unlock) }
	service.HTTP = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		held.Do(func() { settings.mu.Lock(); close(entered) })
		return balanceCancellationResponse(), nil
	})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := balanceQueryAsync(ctx, service, settings)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("balance query never reached settings recheck boundary")
	}
	defer release()
	select {
	case <-done:
		t.Fatal("balance query skipped final settings recheck")
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) || got.result.Remaining != nil {
			t.Fatal("cancelled balance recheck returned provider data", got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("balance recheck retained cancelled waiter")
	}
	release()
	if _, err := service.Query(t.Context(), settings, "p"); err != nil {
		t.Fatal("balance query failed after cancellation", err)
	}
}

func TestAISettingsContextAbortBeforeReplacement(t *testing.T) {
	for _, stage := range []string{"prepared", "temporary-file"} {
		t.Run(stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ai-settings.json")
			store, err := NewSettingsStore(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.Save(testSettings(store.Snapshot().Revision)); err != nil {
				t.Fatal(err)
			}
			before := store.Snapshot()
			disk, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			input := store.Snapshot()
			input.Providers[0].APIKey = "cancelled-before-commit"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks, cancelled := 0, false
			_, err = store.SaveCheckedContext(ctx, input, func() error {
				checks++
				files, globErr := filepath.Glob(filepath.Join(filepath.Dir(path), ".ai-settings-*.tmp"))
				if globErr != nil {
					t.Fatal(globErr)
				}
				if stage == "prepared" && checks == 2 || stage == "temporary-file" && len(files) > 0 {
					cancelled = true
					cancel()
				}
				return nil // Cancellation must be checked after the callback, too.
			})
			after, readErr := os.ReadFile(path)
			if !cancelled || !errors.Is(err, context.Canceled) || readErr != nil || !bytes.Equal(disk, after) || store.Snapshot().Revision != before.Revision {
				t.Fatal("cancelled persistence changed state", cancelled, err, readErr)
			}
			files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".ai-settings-*.tmp"))
			if err != nil || len(files) != 0 {
				t.Fatal("cancelled persistence retained credential file", files, err)
			}
			if _, err := store.SaveContext(t.Context(), input); err != nil {
				t.Fatal("authorized retry failed", err)
			}
		})
	}
}
