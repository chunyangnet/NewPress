package audit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestApplyFileAdmission(t *testing.T) {
	for _, backend := range []string{"nil", "ledger"} {
		for _, allowed := range []bool{false, true} {
			name := backend + "/denied"
			if allowed {
				name = backend + "/allowed"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				var ledger *Ledger
				if backend == "ledger" {
					var err error
					ledger, err = Open(filepath.Join(dir, "audit.jsonl"))
					if err != nil {
						t.Fatal(err)
					}
				}
				denied := errors.New("write admission denied")
				checks, writes := 0, 0
				path, payload := filepath.Join(dir, "fact.json"), []byte("{}")
				committed, err := ledger.ApplyFileChecked(FactComments, Event{Action: "comment.created", ObjectType: "comment", ObjectID: "1", Actor: "system"}, payload, path, func() error {
					checks++
					if !allowed {
						return denied
					}
					return nil
				}, func() error {
					writes++
					return os.WriteFile(path, payload, 0600)
				})
				if checks != 1 || committed != allowed {
					t.Fatal("incorrect admission result", committed, checks, err)
				}
				if allowed {
					if err != nil || writes != 1 {
						t.Fatal("authorized fact was lost", writes, err)
					}
				} else if !errors.Is(err, denied) || writes != 0 {
					t.Fatal("denied fact was written", writes, err)
				}
				if ledger != nil {
					wantRecords := 0
					if allowed {
						wantRecords = 2
					}
					if len(ledger.Records()) != wantRecords || ledger.Ready() != nil {
						t.Fatal("admission changed audit unexpectedly")
					}
				}
			})
		}
	}
}

func TestApplyFileAdmissionReadOnlyWait(t *testing.T) {
	for _, outcome := range []string{"revoked", "cancelled", "allowed"} {
		t.Run(outcome, func(t *testing.T) {
			dir := t.TempDir()
			ledger, err := Open(filepath.Join(dir, "audit.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			denied := errors.New("admission revoked")
			var revoked atomic.Bool
			checks, writes := 0, 0
			entered, done := make(chan struct{}, 1), make(chan error, 1)
			fact := filepath.Join(dir, "fact.json")
			// Model a checkpoint/read holding applyMu without changing sequence.
			ledger.applyMu.Lock()
			go func() {
				_, err := ledger.ApplyFileChecked(FactComments, Event{Action: "comment.updated", ObjectType: "comment", ObjectID: "1", Actor: "system"}, []byte("{}"), fact, func() error {
					checks++
					select {
					case entered <- struct{}{}:
					default:
					}
					if revoked.Load() {
						return denied
					}
					return ctx.Err()
				}, func() error {
					writes++
					return os.WriteFile(fact, []byte("{}"), 0600)
				})
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				ledger.applyMu.Unlock()
				<-done
				t.Fatal("admission did not run outside the audit lock")
			}
			// Observe an actual mutex wait before changing authority. Releasing
			// immediately after entered could race a successful final gate.
			waiting := false
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
					if strings.Contains(stack, "(*Ledger).ApplyFileChecked") && (strings.Contains(stack, "[sync.Mutex.Lock]") || strings.Contains(stack, "[select]")) {
						waiting = true
						break
					}
				}
				if waiting {
					break
				}
				runtime.Gosched()
			}
			switch outcome {
			case "revoked":
				revoked.Store(true)
			case "cancelled":
				cancel()
			}
			ledger.applyMu.Unlock()
			select {
			case err = <-done:
			case <-time.After(time.Second):
				t.Fatal("admission waiter did not finish")
			}
			if !waiting || checks != 2 {
				t.Fatal("admission did not recheck after an observed wait", waiting, checks, err)
			}
			wantRecords := 0
			if outcome == "allowed" {
				wantRecords = 2
				if err != nil || writes != 1 {
					t.Fatal("allowed write was lost", writes, err)
				}
			} else {
				wantErr := denied
				if outcome == "cancelled" {
					wantErr = context.Canceled
				}
				_, statErr := os.Stat(fact)
				if !errors.Is(err, wantErr) || writes != 0 || !errors.Is(statErr, os.ErrNotExist) {
					t.Fatal("rejected audit waiter changed fact", writes, err, statErr)
				}
			}
			if len(ledger.Records()) != wantRecords || ledger.Ready() != nil {
				t.Fatal("admission changed audit unexpectedly")
			}
		})
	}
}

// File-backed account updates hold their store lock while entering ApplyFile.
// Admission reads that account store and must not hold the shared audit lock.
func TestApplyFileAdmissionStoreLockOrder(t *testing.T) {
	dir := t.TempDir()
	ledger, err := Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var users sync.RWMutex
	users.Lock()
	locked := true
	defer func() {
		if locked {
			users.Unlock()
		}
	}()
	entered, checkedDone, userDone := make(chan struct{}, 1), make(chan error, 1), make(chan error, 1)
	go func() {
		fact := filepath.Join(dir, "comments.json")
		_, err := ledger.ApplyFileChecked(FactComments, Event{Action: "comment.updated", ObjectType: "comment", ObjectID: "1", Actor: "system"}, []byte("{}"), fact, func() error {
			select {
			case entered <- struct{}{}:
			default:
			}
			users.RLock()
			defer users.RUnlock()
			return nil
		}, func() error { return os.WriteFile(fact, []byte("{}"), 0600) })
		checkedDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("admission did not reach the account read")
	}
	go func() {
		fact := filepath.Join(dir, "users.json")
		_, err := ledger.ApplyFile(FactUsers, Event{Action: "user.updated", ObjectType: "user", ObjectID: "1", Actor: "system"}, []byte("{}"), fact, func() error { return os.WriteFile(fact, []byte("{}"), 0600) })
		userDone <- err
	}()
	select {
	case err := <-userDone:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		// Release the external lock even when checking a broken implementation,
		// so both goroutines finish and the failure does not leak blocked work.
		t.Error("account update blocked behind an admission callback holding the audit lock")
		users.Unlock()
		locked = false
		select {
		case err := <-userDone:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Fatal("account update did not recover after releasing its lock")
		}
	}
	if locked {
		users.Unlock()
		locked = false
	}
	select {
	case err := <-checkedDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("comment admission did not finish")
	}
	if len(ledger.Records()) != 4 || ledger.Ready() != nil {
		t.Fatal("concurrent fact writes did not complete coherently")
	}
}
