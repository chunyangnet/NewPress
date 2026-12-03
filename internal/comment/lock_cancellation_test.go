package comment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

type commentLockAction struct {
	name     string
	write    bool
	precheck bool
	run      func(context.Context) (bool, error)
}

func commentLockActions(s *FileStore, c Comment) []commentLockAction {
	var actions []commentLockAction
	for _, name := range []string{"ready", "admin", "public", "get", "snapshot", "revisions"} {
		actions = append(actions, commentLockAction{name: name, precheck: true, run: func(ctx context.Context) (bool, error) {
			return commentReadOperation(ctx, s, name)
		}})
	}
	actions = append(actions,
		commentLockAction{name: "states", precheck: true, run: func(ctx context.Context) (bool, error) {
			v, err := s.GetCommentStates(ctx, []int64{c.ID})
			return v == nil, err
		}},
		commentLockAction{name: "counts", precheck: true, run: func(ctx context.Context) (bool, error) {
			v, err := s.CountApprovedByPost(ctx, []int64{c.PostID})
			return v == nil, err
		}},
		commentLockAction{name: "find", run: func(ctx context.Context) (bool, error) {
			request := submissionFixture("lock-existing")
			v, err := s.FindSubmission(ctx, request.Key, request.Fingerprint)
			return v == (SubmissionResult{}), err
		}},
		commentLockAction{name: "pending", run: func(ctx context.Context) (bool, error) {
			v, err := s.PendingActivity(ctx, time.Now().Add(time.Hour), 20)
			return v == nil, err
		}},
		commentLockAction{name: "pending-after", run: func(ctx context.Context) (bool, error) {
			v, err := s.PendingActivityAfter(ctx, time.Now().Add(time.Hour), 20, "")
			return v == nil, err
		}},
	)
	for _, name := range []string{"create", "create-once", "edit", "restore", "reply", "status", "bulk", "delete", "ack"} {
		actions = append(actions, commentLockAction{name: name, write: true, precheck: name != "ack" && name != "create-once", run: func(ctx context.Context) (bool, error) {
			return commentCancelledMutation(ctx, s, c, name)
		}})
	}
	return actions
}

// Keep the conflicting holder locked until the cancelled request returns.
// Releasing the holder together with cancel would also pass with sync.RWMutex.
func TestCommentStoreCancellationWhileContended(t *testing.T) {
	prototypes := commentLockActions(nil, Comment{})
	for _, backend := range []string{"volatile", "file"} {
		for i, prototype := range prototypes {
			for _, holder := range []string{"writer", "reader"} {
				if holder == "reader" && !prototype.write {
					continue
				}
				for _, phase := range []string{"already-cancelled", "cancel", "deadline"} {
					t.Run(fmt.Sprintf("%s/%s/%s/%s", backend, prototype.name, holder, phase), func(t *testing.T) {
						s, path, c := unicodeCommentFixture(t, backend)
						if _, err := s.CreateOnce(t.Context(), submissionFixture("lock-existing")); err != nil {
							t.Fatal(err)
						}
						action := commentLockActions(s, c)[i]
						before := commentWriteState(t, s)
						var document []byte
						if path != "" {
							var err error
							document, err = os.ReadFile(path)
							if err != nil {
								t.Fatal(err)
							}
						}
						ctx, cancel := context.WithCancel(t.Context())
						if phase == "deadline" {
							cancel()
							ctx, cancel = context.WithTimeout(t.Context(), 25*time.Millisecond)
						}
						defer cancel()
						observed := &stateObservedContext{Context: ctx, entered: make(chan struct{})}
						if phase == "already-cancelled" {
							cancel()
						}
						unlock := s.mu.Unlock
						if holder == "reader" {
							s.mu.RLock()
							unlock = s.mu.RUnlock
						} else {
							s.mu.Lock()
						}
						locked := true
						defer func() {
							if locked {
								unlock()
							}
						}()
						type result struct {
							empty bool
							err   error
						}
						started, done := make(chan struct{}), make(chan result, 1)
						go func() {
							close(started)
							empty, err := action.run(observed)
							done <- result{empty, err}
						}()
						<-started
						if phase == "cancel" {
							// Err captures nil before signalling entry, so cancellation
							// cannot be mistaken for an already-cancelled first check.
							select {
							case <-observed.entered:
							case <-time.After(250 * time.Millisecond):
								if action.precheck {
									t.Fatal("operation did not reach its entry check")
								}
								// Old entry points without a precheck block before Err.
							}
							cancel()
						}
						<-ctx.Done()
						var got result
						select {
						case got = <-done:
						case <-time.After(250 * time.Millisecond):
							t.Error("cancelled operation still waits while holder remains locked")
							unlock()
							locked = false
							select {
							case got = <-done:
							case <-time.After(2 * time.Second):
								t.Fatal("operation stuck after holder release")
							}
						}
						if !errors.Is(got.err, ctx.Err()) || !got.empty {
							t.Errorf("cancelled operation returned empty=%v, err=%v; want %v", got.empty, got.err, ctx.Err())
						}
						if locked {
							unlock()
							locked = false
						}
						if !bytes.Equal(before, commentWriteState(t, s)) {
							t.Fatal("cancelled operation changed state, revisions, events or receipts")
						}
						if path != "" {
							after, err := os.ReadFile(path)
							if err != nil || !bytes.Equal(document, after) {
								t.Fatal("cancelled operation changed file", err)
							}
						}
						live, stop := context.WithTimeout(t.Context(), 2*time.Second)
						defer stop()
						if _, err := action.run(live); err != nil {
							t.Fatal("normal retry failed", err)
						}
						committed := commentWriteState(t, s)
						if action.name == "create-once" {
							receipt, err := s.CreateOnce(live, submissionFixture("cancel-mutation"))
							if err != nil || !receipt.Replayed || !bytes.Equal(committed, commentWriteState(t, s)) {
								t.Fatal("retry duplicated a committed comment", receipt, err)
							}
						}
						if path != "" {
							reopened, err := NewFileStore(path, false)
							if err != nil || !bytes.Equal(committed, commentWriteState(t, reopened)) {
								t.Fatal("retry did not persist consistently", err)
							}
						}
					})
				}
			}
		}
	}
}

func TestCommentStoreParallelReaders(t *testing.T) {
	s, _, c := unicodeCommentFixture(t, "volatile")
	if _, err := s.CreateOnce(t.Context(), submissionFixture("lock-existing")); err != nil {
		t.Fatal(err)
	}
	for _, action := range commentLockActions(s, c) {
		if action.write {
			continue
		}
		t.Run(action.name, func(t *testing.T) {
			s.mu.RLock()
			defer s.mu.RUnlock()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if _, err := action.run(ctx); err != nil {
				t.Fatal("reader was blocked by another reader", err)
			}
		})
	}
}

func BenchmarkCommentLockPaths(b *testing.B) {
	for _, size := range []int{1, 1024} {
		for _, kind := range []string{"background", "request"} {
			for _, operation := range []string{"get", "public"} {
				b.Run(fmt.Sprintf("n%d/%s/%s", size, kind, operation), func(b *testing.B) {
					s := commentReadFixture(size)
					b.ReportAllocs()
					for b.Loop() {
						ctx, cancel := context.Background(), context.CancelFunc(func() {})
						if kind == "request" {
							ctx, cancel = context.WithCancel(ctx)
						}
						if operation == "get" {
							if _, err := s.Get(ctx, 1); err != nil {
								b.Fatal(err)
							}
						} else if _, _, err := s.ListApproved(ctx, 1, 20, 0); err != nil {
							b.Fatal(err)
						}
						cancel()
					}
				})
			}
		}
	}
}
