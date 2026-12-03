package audit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestApplyFileContextBoundaries(t *testing.T) {
	for _, backend := range []string{"nil", "ledger"} {
		for _, boundary := range []string{"before", "check", "write", "write-error"} {
			t.Run(backend+"/"+boundary, func(t *testing.T) {
				dir := t.TempDir()
				var ledger *Ledger
				if backend == "ledger" {
					var err error
					ledger, err = Open(filepath.Join(dir, "audit.jsonl"))
					if err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if boundary == "before" {
					cancel()
				}
				path, payload, checks, writes := filepath.Join(dir, "fact.json"), []byte("{}"), 0, 0
				committed, err := ledger.ApplyFileCheckedContext(ctx, FactComments, Event{Action: "comment.updated", ObjectType: "comment", ObjectID: "1", Actor: "test"}, payload, path, func() error {
					checks++
					if boundary == "check" {
						cancel()
					}
					return nil
				}, func() error {
					writes++
					cancel()
					if boundary == "write-error" {
						return context.Canceled
					}
					return os.WriteFile(path, payload, 0600)
				})
				var protocolErr *ApplyError
				if boundary == "write" {
					if !committed || err != nil || writes != 1 {
						t.Fatal("cancellation hid committed fact", committed, writes, err)
					}
					if data, err := os.ReadFile(path); err != nil || string(data) != "{}" {
						t.Fatal("fact missing", err)
					}
				} else {
					if committed || !errors.Is(err, context.Canceled) {
						t.Fatal("cancellation result lost", committed, err)
					}
					if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("cancelled fact was written", err)
					}
					wantProtocolError := backend == "ledger" && boundary == "write-error"
					if errors.As(err, &protocolErr) != wantProtocolError {
						t.Fatal("admission rejection confused with protocol failure", err)
					}
				}
				wantWrites, wantChecks := 1, 1
				if boundary == "before" {
					wantWrites, wantChecks = 0, 0
				} else if boundary == "check" {
					wantWrites = 0
				}
				if writes != wantWrites || checks != wantChecks {
					t.Fatal("incorrect writer or check calls", writes, checks)
				}
				if ledger != nil {
					wantRecords := 0
					if wantWrites == 1 {
						wantRecords = 2
					}
					records := ledger.Records()
					if len(records) != wantRecords || ledger.Ready() != nil {
						t.Fatal("cancellation damaged protocol")
					}
					if wantRecords > 0 {
						phase := "commit"
						if boundary == "write-error" {
							phase = "abort"
						}
						if records[1].Phase != phase {
							t.Fatal("wrong final phase", records[1].Phase)
						}
					}
					reopened, err := Open(filepath.Join(dir, "audit.jsonl"))
					if err != nil || reopened.Ready() != nil {
						t.Fatal("ledger did not reopen cleanly", err)
					}
				}
			})
		}
	}
}

func TestLedgerListCancelledEmpty(t *testing.T) {
	ledger, err := Open(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	page, err := ledger.List(ctx, Query{})
	if !errors.Is(err, context.Canceled) || page.Events != nil || page.Total != 0 {
		t.Fatal("empty ledger ignored cancellation", page, err)
	}
	if err := ledger.ReadyContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("readiness ignored cancellation", err)
	}
	if err := ledger.Ready(); err != nil {
		t.Fatal(err)
	}
}

type protocolWaitContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (c *protocolWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

func TestAuditProtocolCancelledQueue(t *testing.T) {
	var mu protocolMutex
	mu.Lock()
	held := true
	defer func() {
		if held {
			mu.Unlock()
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const workers = 32
	done := make(chan error, workers)
	for range workers {
		observed := &protocolWaitContext{Context: ctx, entered: make(chan struct{})}
		go func() {
			err := mu.LockContext(observed)
			if err == nil {
				mu.Unlock()
			}
			done <- err
		}()
		select {
		case <-observed.entered:
		case <-time.After(time.Second):
			t.Fatal("waiter did not enter queue")
		}
	}
	live := make(chan error, 1)
	observed := &protocolWaitContext{Context: t.Context(), entered: make(chan struct{})}
	go func() {
		err := mu.LockContext(observed)
		if err == nil {
			mu.Unlock()
		}
		live <- err
	}()
	<-observed.entered
	cancel()
	for range workers {
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("cancelled queue retained a waiter")
		}
	}
	select {
	case err := <-live:
		t.Fatal("live waiter bypassed holder", err)
	default:
	}
	mu.Unlock()
	held = false
	select {
	case err := <-live:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled queue stranded live waiter")
	}
	if !mu.TryLock() {
		t.Fatal("cancelled waiters leaked permit")
	}
	mu.Unlock()
}
