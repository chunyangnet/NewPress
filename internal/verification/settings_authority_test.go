package verification

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/settingswrite"
)

func verificationSaveContext(s *Store, ctx context.Context, input Settings) (Settings, error) {
	if current, ok := any(s).(interface {
		SaveContext(context.Context, Settings) (Settings, error)
	}); ok {
		return current.SaveContext(ctx, input)
	}
	return s.Save(input)
}

func verificationSnapshotContext(s *Store, ctx context.Context) (Settings, error) {
	if current, ok := any(s).(interface {
		SnapshotContext(context.Context) (Settings, error)
	}); ok {
		return current.SnapshotContext(ctx)
	}
	return s.Snapshot(), nil
}

func verificationWaitStack(t *testing.T, id, method string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		b := make([]byte, 1<<20)
		for _, stack := range strings.Split(string(b[:runtime.Stack(b, true)]), "\n\n") {
			if strings.HasPrefix(stack, "goroutine "+id+" ") && strings.Contains(stack, method) && (strings.Contains(stack, "(*Weighted).Acquire(") || strings.Contains(stack, "sync.runtime_SemacquireRWMutex") || strings.Contains(stack, "sync.runtime_SemacquireMutex")) {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("settings request did not enter real lock wait")
}

func TestVerificationSettingsWaitAuthority(t *testing.T) {
	for _, operation := range []string{"save", "snapshot"} {
		for _, change := range []string{"revoked", "cancel", "allowed"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "verification.json")
				s, err := NewStore(path)
				if err != nil {
					t.Fatal(err)
				}
				seed := s.Snapshot()
				seed.Enabled = true
				if _, err := s.Save(seed); err != nil {
					t.Fatal(err)
				}
				before := s.Snapshot()
				disk, _ := os.ReadFile(path)
				input := clone(before, true)
				input.Enabled = false
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				denied := errors.New("synthetic original authority revoked")
				var revoked atomic.Bool
				ctx = settingswrite.WithAccess(ctx, func(context.Context) error {
					if revoked.Load() {
						return denied
					}
					return nil
				})
				s.mu.Lock()
				held := true
				defer func() {
					if held {
						s.mu.Unlock()
					}
				}()
				started, done := make(chan string, 1), make(chan error, 1)
				go func() {
					b := make([]byte, 100)
					n := runtime.Stack(b, false)
					started <- strings.Fields(string(b[:n]))[1]
					var e error
					if operation == "save" {
						_, e = verificationSaveContext(s, ctx, input)
					} else {
						_, e = verificationSnapshotContext(s, ctx)
					}
					done <- e
				}()
				method := "verificationSaveContext("
				if operation == "snapshot" {
					method = "verificationSnapshotContext("
				}
				verificationWaitStack(t, <-started, method)
				if change == "revoked" {
					revoked.Store(true)
				}
				var result error
				if change == "cancel" {
					cancel()
					select {
					case result = <-done:
					case <-time.After(750 * time.Millisecond):
						t.Error("canceled request remained blocked")
						s.mu.Unlock()
						held = false
						result = <-done
					}
					if !errors.Is(result, context.Canceled) {
						t.Error("canceled request completed", result)
					}
				} else {
					s.mu.Unlock()
					held = false
					select {
					case result = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("request did not finish")
					}
					if change == "revoked" && !errors.Is(result, denied) {
						t.Error("revoked request accepted", result)
					}
					if change == "allowed" && result != nil {
						t.Fatal(result)
					}
				}
				if held {
					s.mu.Unlock()
					held = false
				}
				after := s.Snapshot()
				saved, _ := os.ReadFile(path)
				if operation == "save" && change == "allowed" {
					if after.Enabled || after.Revision == before.Revision {
						t.Error("allowed mutation missing")
					}
				} else if !reflect.DeepEqual(before, after) || !bytes.Equal(disk, saved) {
					t.Error("denied/read request changed settings")
				}
				reopened, err := NewStore(path)
				if err != nil || !reflect.DeepEqual(reopened.Snapshot(), after) {
					t.Fatal("disk and memory differ", err)
				}
			})
		}
	}
}

func TestVerificationSettingsRejectBeforeReplace(t *testing.T) {
	for _, memory := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "memory"}[memory], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "verification.json")
			if memory {
				path = ""
			}
			s, err := NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			seed := s.Snapshot()
			if _, err = s.Save(seed); err != nil {
				t.Fatal(err)
			}
			before := s.Snapshot()
			disk, _ := os.ReadFile(path)
			input := clone(before, true)
			input.Enabled = true
			denied := errors.New("final settings authority rejected")
			checks := 0
			ctx := settingswrite.WithAccess(t.Context(), func(context.Context) error {
				checks++
				if !reflect.DeepEqual(s.settings, clone(before, false)) {
					t.Error("callback saw published candidate")
				}
				temps, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".verification-*.tmp"))
				if memory && checks >= 3 || !memory && len(temps) > 0 {
					return denied
				}
				return nil
			})
			if _, err = verificationSaveContext(s, ctx, input); !errors.Is(err, denied) {
				t.Error("prepared write committed", err, checks)
			}
			current, _ := os.ReadFile(path)
			if !reflect.DeepEqual(s.Snapshot(), before) || !bytes.Equal(disk, current) {
				t.Error("rejected commit changed state")
			}
			if path != "" {
				temp, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".verification-*.tmp"))
				if len(temp) != 0 {
					t.Error("rejected commit left temporary files", temp)
				}
			}
		})
	}
}

func TestVerificationSettingsEncodedSizeRoundTrip(t *testing.T) {
	for _, kind := range []string{"normal", "escaped"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "verification.json")
			s, err := NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.Save(s.Snapshot()); err != nil {
				t.Fatal(err)
			}
			before := s.Snapshot()
			disk, _ := os.ReadFile(path)
			input := clone(before, true)
			value := strings.Repeat("A", 2048)
			if kind == "escaped" {
				value = strings.Repeat("<", 2048)
			}
			for _, id := range []string{"geetest", "tencent", "turnstile", "hcaptcha", "recaptcha_v2", "recaptcha_v3"} {
				p := Provider{ID: id, SiteKey: value, Secret: value, SecretID: value, APISecret: value}
				if id == "tencent" {
					p.SiteKey = "12345"
				}
				input.Providers = append(input.Providers, p)
			}
			_, err = s.Save(input)
			if kind == "escaped" {
				if err == nil {
					t.Error("accepted settings exceed the 64 KiB startup limit")
				}
				current, _ := os.ReadFile(path)
				if !bytes.Equal(current, disk) || !reflect.DeepEqual(before, s.Snapshot()) {
					t.Error("oversized settings replaced working configuration")
				}
			} else if err != nil {
				t.Fatal("valid bounded settings rejected", err)
			}
			reopened, reopenErr := NewStore(path)
			if reopenErr != nil {
				t.Fatal("successful save cannot reopen", reopenErr)
			}
			if !reflect.DeepEqual(reopened.Snapshot(), s.Snapshot()) {
				t.Error("reopened settings differ")
			}
		})
	}
}

func TestVerificationSettingsRecoverInterruptedWindowsReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "verification.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	input := store.Snapshot()
	input.Providers = []Provider{{ID: "turnstile", SiteKey: "site-key", Secret: "server-secret"}}
	saved, err := store.Save(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture should simulate interrupted replacement: %v", err)
	}
	recovered, err := NewStore(path)
	if err != nil {
		t.Fatal("failed to load last committed rollback file", err)
	}
	if !reflect.DeepEqual(recovered.Snapshot(), saved) {
		t.Fatal("rollback file was not restored as the current settings")
	}
}
