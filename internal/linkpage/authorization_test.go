package linkpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func linkPageAllState(t *testing.T, s *FileStore) []byte {
	t.Helper()
	s.mu.RLock()
	b, err := json.Marshal(s.boards)
	s.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	if s.path != "" {
		disk, err := os.ReadFile(s.path)
		if err != nil {
			t.Fatal(err)
		}
		b = append(b, disk...)
	}
	return b
}

func linkPageAuthorityCommand(t *testing.T, store *FileStore, now time.Time, operation string) (string, Command) {
	t.Helper()
	slug, settings := "authority", Defaults()
	settings.Name = "Changed name"
	cmd := Command{Action: operation, Key: "authority-write-command", Version: 1, ExpectedUserID: 1}
	switch operation {
	case "create":
		slug, cmd.Version, cmd.Settings = "new-board", 0, &settings
	case "configure":
		cmd.Settings = &settings
	case "save_item", "replay", "delete_item":
		cmd.Action, cmd.Item = "save_item", &Item{Name: "Private link", URL: "https://example.com/", Enabled: true}
		if operation != "save_item" {
			result, err := store.Apply(t.Context(), slug, Actor{ID: 1, Admin: true}, cmd, now)
			if err != nil {
				t.Fatal(err)
			}
			if operation == "delete_item" {
				cmd = Command{Action: operation, Key: "authority-delete-command", Version: result.Version, ExpectedUserID: 1, ItemID: result.ItemID}
			}
		}
	default:
		t.Fatal("unknown operation", operation)
	}
	return slug, cmd
}

func TestLinkPageStoreWriteAuthority(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, operation := range []string{"create", "configure", "save_item", "delete_item", "replay"} {
			for _, outcome := range []string{"denied-entry", "denied-commit", "cancel-commit", "changed-id", "downgrade-entry", "downgrade-commit", "allowed"} {
				t.Run(fmt.Sprintf("disk=%t/%s/%s", disk, operation, outcome), func(t *testing.T) {
					s, now := linkPageAuthorityFixture(t, disk)
					actor := Actor{ID: 1, Admin: true}
					slug, cmd := linkPageAuthorityCommand(t, s, now, operation)
					before := linkPageAllState(t, s)
					parent, cancel := context.WithCancel(t.Context())
					defer cancel()
					checks, denied := 0, errors.New("session revoked")
					ctx := WithWriteActor(parent, func(context.Context) (Actor, error) {
						checks++
						if outcome == "denied-entry" || outcome == "denied-commit" && checks == 2 {
							return Actor{}, denied
						}
						if outcome == "cancel-commit" && checks == 2 {
							cancel()
						}
						if outcome == "changed-id" && checks == 2 {
							return Actor{ID: 2, Admin: true}, nil
						}
						if outcome == "downgrade-entry" || outcome == "downgrade-commit" && checks == 2 {
							return Actor{ID: 1}, nil
						}
						return actor, nil
					})
					result, err := s.Apply(ctx, slug, actor, cmd, now)
					after := linkPageAllState(t, s)
					if outcome == "allowed" {
						if err != nil || checks != 2 || result.Replay != (operation == "replay") || bytes.Equal(before, after) != (operation == "replay") {
							t.Fatal("allowed write/replay", result, err, checks)
						}
					} else {
						want, wantChecks := denied, 2
						switch outcome {
						case "denied-entry":
							wantChecks = 1
						case "cancel-commit":
							want = context.Canceled
						case "changed-id", "downgrade-commit":
							want = ErrForbidden
						case "downgrade-entry":
							want, wantChecks = ErrForbidden, 1
						}
						if !errors.Is(err, want) || result != (Result{}) || checks != wantChecks || !bytes.Equal(before, after) {
							t.Fatal("rejection changed boards, receipts or file", result, err, checks)
						}
					}
					if disk {
						entries, err := filepath.Glob(filepath.Join(filepath.Dir(s.path), ".linkpage-*"))
						if err != nil || len(entries) != 0 {
							t.Fatal("staged file leaked", entries, err)
						}
						reopened, err := NewFileStore(s.path)
						if err != nil || !bytes.Equal(after, linkPageAllState(t, reopened)) {
							t.Fatal("restart differs", err)
						}
					}
				})
			}
		}
	}
}

func TestLinkPageWriteActorAfterLockWait(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, outcome := range []string{"denied", "downgraded", "allowed"} {
			t.Run(fmt.Sprintf("disk=%t/%s", disk, outcome), func(t *testing.T) {
				s, now := linkPageAuthorityFixture(t, disk)
				owner := Actor{ID: 1, Admin: true}
				slug, cmd := linkPageAuthorityCommand(t, s, now, "save_item")
				before := linkPageAllState(t, s)
				var changed atomic.Bool
				denied := errors.New("session revoked while waiting")
				ctx := WithWriteActor(t.Context(), func(context.Context) (Actor, error) {
					if !changed.Load() {
						t.Error("authority resolved before storage lock")
					}
					if outcome == "denied" {
						return Actor{}, denied
					}
					if outcome == "downgraded" {
						return Actor{ID: 1}, nil
					}
					return owner, nil
				})
				s.mu.Lock()
				locked := true
				defer func() {
					if locked {
						s.mu.Unlock()
					}
				}()
				started, done := make(chan string, 1), make(chan error, 1)
				go func() {
					buf := make([]byte, 80)
					n := runtime.Stack(buf, false)
					started <- strings.Fields(string(buf[:n]))[1]
					_, err := s.Apply(ctx, slug, owner, cmd, now)
					done <- err
				}()
				linkPageWaitForLock(t, <-started, "Apply")
				changed.Store(true)
				s.mu.Unlock()
				locked = false
				select {
				case err := <-done:
					var want error
					if outcome == "denied" {
						want = denied
					} else if outcome == "downgraded" {
						want = ErrForbidden
					}
					if !errors.Is(err, want) || bytes.Equal(before, linkPageAllState(t, s)) != (want != nil) {
						t.Fatal("waiter used stale authority", err, want)
					}
				case <-time.After(time.Second):
					t.Fatal("released waiter stuck")
				}
			})
		}
	}
}
