package community

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

func TestCommunityWriteActorBoundary(t *testing.T) {
	for _, backend := range []string{"memory", "file", "audit"} {
		for _, boundary := range []string{"entry", "commit"} {
			for _, change := range []string{"denied", "cancel", "identity", "downgraded", "member", "allowed"} {
				t.Run(backend+"/"+boundary+"/"+change, func(t *testing.T) {
					s, files, root, now := communityLockFixture(t, backend != "memory")
					if backend == "file" {
						s.audit = nil
					}
					before := communityState(t, s, files, root)
					parent, cancel := context.WithCancel(t.Context())
					defer cancel()
					denied, calls := errors.New("session denied"), 0
					original := Actor{ID: 3, Admin: true}
					if change == "member" {
						original.ID = 2
					}
					ctx := WithWriteActor(parent, func(context.Context) (Actor, error) {
						calls++
						if boundary == "commit" && calls == 1 {
							return original, nil
						}
						switch change {
						case "denied":
							return Actor{}, denied
						case "cancel":
							cancel()
						case "identity":
							return Actor{ID: 9, Admin: true}, nil
						case "downgraded", "member":
							return Actor{ID: original.ID}, nil
						}
						return original, nil
					})
					cmd := Command{Action: "topic", Key: "authority-new-topic", Version: 3, Title: "New topic", Body: "New body", Kind: "discussion"}
					result, err := s.Apply(ctx, "locks", original, cmd, now)
					if change == "allowed" || change == "member" {
						if err != nil || result.Version != 4 {
							t.Fatal("authorized command failed", result, err, calls)
						}
						return
					}
					want := ErrForbidden
					if change == "denied" {
						want = denied
					} else if change == "cancel" {
						want = context.Canceled
					}
					if !errors.Is(err, want) || result != (Result{}) {
						t.Error("revoked command accepted", result, err, calls)
					}
					if !bytes.Equal(before, communityState(t, s, files, root)) {
						t.Error("denied command changed metadata, receipts, activity, or audit")
					}
					if err := s.Ready(t.Context()); err != nil {
						t.Fatal("rejection poisoned store", err)
					}
					if _, err := s.Apply(t.Context(), "locks", original, cmd, now); err != nil {
						t.Fatal("live retry failed", err)
					}
				})
			}
		}
	}
}

func TestCommunityWriteActorAfterStoreWait(t *testing.T) {
	for _, disk := range []bool{false, true} {
		t.Run(fmt.Sprint(disk), func(t *testing.T) {
			s, files, root, now := communityLockFixture(t, disk)
			before := communityState(t, s, files, root)
			var revoked atomic.Bool
			ctx := WithWriteActor(t.Context(), func(context.Context) (Actor, error) {
				if revoked.Load() {
					return Actor{}, ErrForbidden
				}
				return Actor{ID: 1, Admin: true}, nil
			})
			s.mu.Lock()
			var once sync.Once
			unlock := func() { once.Do(s.mu.Unlock) }
			defer unlock()
			started, done := make(chan string, 1), make(chan error, 1)
			go func() {
				buf := make([]byte, 80)
				n := runtime.Stack(buf, false)
				started <- strings.Fields(string(buf[:n]))[1]
				_, err := s.Apply(ctx, "locks", Actor{ID: 1, Admin: true}, Command{Action: "topic", Key: "authority-lock-topic", Version: 3, Title: "New topic", Body: "New body", Kind: "discussion"}, now)
				done <- err
			}()
			communityWaitForLock(t, <-started, "(*FileStore).Apply")
			revoked.Store(true)
			unlock()
			if err := <-done; !errors.Is(err, ErrForbidden) || !bytes.Equal(before, communityState(t, s, files, root)) {
				t.Fatal("revoked lock waiter committed", err)
			}
		})
	}
}

func TestCommunityWriteActorAuditAdmissionWait(t *testing.T) {
	for _, outcome := range []string{"denied", "allowed"} {
		t.Run(outcome, func(t *testing.T) {
			s, _, root, now := communityLockFixture(t, true)
			before, err := os.ReadFile(s.path)
			if err != nil {
				t.Fatal(err)
			}
			beforeRecords := len(s.audit.Records())
			entered, release, holderDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			var startOnce, releaseOnce sync.Once
			unlock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unlock()
			var revoked atomic.Bool
			checks := 0
			ctx := WithWriteActor(t.Context(), func(context.Context) (Actor, error) {
				checks++
				if checks == 2 {
					// Begin contention after unchanged has finished and during the
					// first audit admission callback. The callback must run again.
					startOnce.Do(func() {
						go func() {
							path := filepath.Join(root, "other.json")
							_, err := s.audit.ApplyFile(audit.FactNavigation, audit.Event{Action: "navigation.updated", ObjectType: "navigation", ObjectID: "all", Actor: "system"}, []byte("{}"), path, func() error {
								close(entered)
								<-release
								return os.WriteFile(path, []byte("{}"), 0600)
							})
							holderDone <- err
						}()
					})
					<-entered
				}
				if revoked.Load() {
					return Actor{}, ErrForbidden
				}
				return Actor{ID: 1, Admin: true}, nil
			})
			started, done := make(chan string, 1), make(chan error, 1)
			go func() {
				buf := make([]byte, 80)
				n := runtime.Stack(buf, false)
				started <- strings.Fields(string(buf[:n]))[1]
				_, err := s.Apply(ctx, "locks", Actor{ID: 1, Admin: true}, Command{Action: "topic", Key: "authority-audit-topic", Version: 3, Title: "New topic", Body: "New body", Kind: "discussion"}, now)
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("audit admission not reached")
			}
			communityWaitForLock(t, <-started, "(*FileStore).commitLocked")
			if outcome == "denied" {
				revoked.Store(true)
			}
			unlock()
			if err := <-holderDone; err != nil {
				t.Fatal(err)
			}
			err = <-done
			after, readErr := os.ReadFile(s.path)
			if outcome == "denied" {
				if !errors.Is(err, ErrForbidden) || readErr != nil || !bytes.Equal(before, after) || len(s.audit.Records()) != beforeRecords+2 {
					t.Fatal("revoked audit waiter committed", err, readErr)
				}
			} else if err != nil || checks < 3 || bytes.Equal(before, after) || len(s.audit.Records()) != beforeRecords+4 {
				t.Fatal("allowed audit waiter failed to revalidate", err, checks)
			}
			if err := s.Ready(t.Context()); err != nil {
				t.Fatal("admission poisoned store", err)
			}
		})
	}
}

func TestCommunityWriteActorChangedReplyProjection(t *testing.T) {
	s, files, root, now := communityLockFixture(t, false)
	owner := Actor{ID: 1, Admin: true}
	apply := func(cmd Command) Result {
		t.Helper()
		cmd.Version = s.circles["locks"].Version
		cmd.Key = fmt.Sprintf("visibility-command-%d", cmd.Version)
		result, err := s.Apply(t.Context(), "locks", owner, cmd, now)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	yes := true
	for range 25 {
		reply := apply(Command{Action: "reply", TopicID: 1, Body: "Hidden reply"})
		apply(Command{Action: "hide_reply", TopicID: 1, ReplyID: reply.ReplyID, Enabled: &yes})
	}
	before := communityState(t, s, files, root)
	checks := 0
	ctx := WithWriteActor(t.Context(), func(context.Context) (Actor, error) {
		checks++
		return Actor{ID: 2, Admin: checks == 1}, nil
	})
	cmd := Command{Action: "reply", Key: "member-reply-projection", Version: s.circles["locks"].Version, TopicID: 1, Body: "Visible reply"}
	result, err := s.Apply(ctx, "locks", Actor{ID: 2, Admin: true}, cmd, now)
	if !errors.Is(err, ErrConflict) || result != (Result{}) || !bytes.Equal(before, communityState(t, s, files, root)) {
		t.Fatal("role change exposed old reply page or changed receipt", result, err)
	}
	result, err = s.Apply(t.Context(), "locks", Actor{ID: 2}, cmd, now)
	if err != nil || result.ReplyPage != 1 {
		t.Fatal("fresh member retry did not use current visibility", result, err)
	}
}
