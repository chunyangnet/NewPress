package feedback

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

func feedbackAllState(t *testing.T, s *FileStore) []byte {
	t.Helper()
	s.mu.RLock()
	b, err := json.Marshal(s.boards)
	s.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	if s.path != "" {
		disk, err := os.ReadFile(s.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		b = append(b, disk...)
	}
	return b
}

func TestFeedbackStoreWriteAuthority(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, operation := range []string{"create", "configure", "submit", "replay"} {
			for _, outcome := range []string{"denied-entry", "denied-commit", "cancel-commit", "changed-id", "allowed"} {
				t.Run(fmt.Sprintf("disk=%t/%s/%s", disk, operation, outcome), func(t *testing.T) {
					s, now := feedbackAuthorityFixture(t, disk)
					actor := Actor{ID: 1, Admin: true}
					settings := Defaults()
					settings.Name = "Changed name"
					slug := "authority"
					cmd := Command{Action: operation, Key: "authority-write-command", Version: 1, Title: "New feedback", Body: "Feedback body", Kind: "issue"}
					switch operation {
					case "create":
						slug, cmd.Version, cmd.Settings = "new-board", 0, &settings
						cmd.Title, cmd.Body, cmd.Kind = "", "", ""
					case "configure":
						cmd.Settings = &settings
						cmd.Title, cmd.Body, cmd.Kind = "", "", ""
					case "replay":
						cmd.Action = "submit"
						if _, err := s.Apply(t.Context(), slug, actor, cmd, now); err != nil {
							t.Fatal(err)
						}
					}
					before := feedbackAllState(t, s)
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
						return actor, nil
					})
					result, err := s.Apply(ctx, slug, actor, cmd, now)
					after := feedbackAllState(t, s)
					if outcome == "allowed" {
						if err != nil || result.Replay != (operation == "replay") || checks != 2 {
							t.Fatal("allowed command failed", result, err, checks)
						}
						if (operation == "replay") != bytes.Equal(before, after) {
							t.Fatal("write/replay changed unexpected state")
						}
					} else {
						want, wantChecks := denied, 2
						switch outcome {
						case "denied-entry":
							wantChecks = 1
						case "cancel-commit":
							want = context.Canceled
						case "changed-id":
							want = ErrForbidden
						}
						if !errors.Is(err, want) || result != (Result{}) || checks != wantChecks || !bytes.Equal(before, after) {
							t.Fatal("rejection changed boards, receipts or file", result, err, checks)
						}
					}
					if disk {
						entries, err := filepath.Glob(filepath.Join(filepath.Dir(s.path), ".feedback-*"))
						if err != nil || len(entries) != 0 {
							t.Fatal("staged file leaked", entries, err)
						}
						reopened, err := NewFileStore(s.path)
						if err != nil || !bytes.Equal(after, feedbackAllState(t, reopened)) {
							t.Fatal("restart differs", err)
						}
					}
				})
			}
		}
	}
}

func TestFeedbackStoreRoleChange(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, boundary := range []string{"entry", "commit"} {
			for _, operation := range []string{"submit", "edit", "unmoderated-submit", "reply", "official-reply", "configure", "role-slice"} {
				t.Run(fmt.Sprintf("disk=%t/%s/%s", disk, boundary, operation), func(t *testing.T) {
					s, now := feedbackAuthorityFixture(t, disk)
					actor := Actor{ID: 1, Admin: true}
					settings := Defaults()
					settings.Moderation = operation != "unmoderated-submit"
					settings.Permissions = append(settings.Permissions, Grant{Role: "moderator", Read: true, Submit: true, Comment: true, Moderate: true})
					_, err := s.Apply(t.Context(), "authority", actor, Command{Action: "configure", Key: "role-change-settings", Version: 1, Settings: &settings}, now)
					if err != nil {
						t.Fatal(err)
					}
					cmd := Command{Action: "submit", Key: "role-change-command", Version: 2, Title: "Fresh feedback", Body: "Feedback body", Kind: "issue"}
					if operation == "edit" || operation == "reply" || operation == "official-reply" {
						seed := cmd
						seed.Key = "role-change-seed-item"
						result, err := s.Apply(t.Context(), "authority", actor, seed, now)
						if err != nil {
							t.Fatal(err)
						}
						cmd.ItemID, cmd.Version, cmd.Action = result.ItemID, result.Version, operation
						if operation != "edit" {
							cmd.Title, cmd.Kind = "", ""
						}
						if operation == "official-reply" {
							cmd.Action, cmd.Official = "reply", true
						}
					} else if operation == "configure" {
						settings.Name = "Changed name"
						cmd.Action, cmd.Settings = "configure", &settings
						cmd.Title, cmd.Body, cmd.Kind = "", "", ""
					}
					if operation == "role-slice" {
						actor = Actor{ID: 1, Roles: []string{"moderator"}}
					}
					before := feedbackAllState(t, s)
					checks := 0
					ctx := WithWriteActor(t.Context(), func(context.Context) (Actor, error) {
						checks++
						if boundary == "entry" || checks == 2 {
							if operation == "role-slice" {
								actor.Roles[0] = "subscriber"
								return actor, nil
							}
							return Actor{ID: 1, Roles: []string{"subscriber"}}, nil
						}
						return actor, nil
					})
					result, err := s.Apply(ctx, "authority", actor, cmd, now)
					var want error
					if operation == "official-reply" || operation == "configure" {
						want = ErrForbidden
					} else if boundary == "commit" && (operation == "submit" || operation == "edit" || operation == "role-slice") {
						want = ErrConflict
					}
					if !errors.Is(err, want) {
						t.Fatal("role change outcome", result, err, want)
					}
					if want != nil {
						if result != (Result{}) || !bytes.Equal(before, feedbackAllState(t, s)) {
							t.Fatal("changed authority committed stale candidate")
						}
					} else {
						b, err := s.Get(t.Context(), "authority")
						if err != nil || len(b.Items) != 1 || b.Version != cmd.Version+1 {
							t.Fatal("authorized write failed", b.Version, err)
						}
						visibility := "public"
						if operation == "submit" || operation == "edit" || operation == "role-slice" {
							visibility = "pending"
						}
						if b.Items[0].Visibility != visibility {
							t.Fatal("moderation bypassed", b.Items[0].Visibility, visibility)
						}
					}
				})
			}
		}
	}
}

func TestFeedbackWriteActorAfterLockWait(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, outcome := range []string{"denied", "downgraded", "allowed"} {
			t.Run(fmt.Sprintf("disk=%t/%s", disk, outcome), func(t *testing.T) {
				s, now := feedbackAuthorityFixture(t, disk)
				owner := Actor{ID: 1, Admin: true}
				settings := Defaults()
				settings.Moderation = true
				if _, err := s.Apply(t.Context(), "authority", owner, Command{Action: "configure", Key: "wait-settings-configure", Version: 1, Settings: &settings}, now); err != nil {
					t.Fatal(err)
				}
				before := feedbackAllState(t, s)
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
						return Actor{ID: 1, Roles: []string{"subscriber"}}, nil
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
					_, err := s.Apply(ctx, "authority", owner, Command{Action: "submit", Key: "wait-authority-submit", Version: 2, Title: "Queued feedback", Body: "Feedback body", Kind: "issue"}, now)
					done <- err
				}()
				feedbackWaitForLock(t, <-started, "Apply")
				changed.Store(true)
				s.mu.Unlock()
				locked = false
				select {
				case err := <-done:
					if outcome == "denied" {
						if !errors.Is(err, denied) || !bytes.Equal(before, feedbackAllState(t, s)) {
							t.Fatal("revoked waiter committed", err)
						}
					} else {
						b, readErr := s.Get(t.Context(), "authority")
						visibility := "public"
						if outcome == "downgraded" {
							visibility = "pending"
						}
						if err != nil || readErr != nil || len(b.Items) != 1 || b.Items[0].Visibility != visibility {
							t.Fatal("waiter used stale authority", err, readErr)
						}
					}
				case <-time.After(time.Second):
					t.Fatal("released waiter stuck")
				}
			})
		}
	}
}
