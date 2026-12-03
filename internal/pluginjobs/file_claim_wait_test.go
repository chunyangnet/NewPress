package pluginjobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFileQueueCancellationWhileLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	queue := testQueue(t, path)
	now := time.Now().UTC()
	job, err := queue.Enqueue(t.Context(), testInput(), now)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backend := queue.Backend.(*FileBackend)
	maintenance, err := NewFileMaintenance(path)
	if err != nil {
		t.Fatal(err)
	}
	ref := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name string
		lock sync.Locker
		run  func(context.Context) error
	}{
		{"claim", &backend.mu, func(ctx context.Context) error { _, _, err := queue.Claim(ctx, now); return err }},
		{"list", &backend.mu, func(ctx context.Context) error { _, err := queue.List(ctx, Query{Plugin: job.Plugin}); return err }},
		{"inspect-online", &backend.mu, func(ctx context.Context) error { _, err := queue.InspectRecords(ctx, DiagnosticQuery{}); return err }},
		{"quarantines-online", &backend.mu, func(ctx context.Context) error { _, err := queue.ListQuarantines(ctx, DiagnosticQuery{}); return err }},
		{"inspect-offline", &maintenance.mu, func(ctx context.Context) error {
			_, err := maintenance.InspectRecords(ctx, DiagnosticQuery{})
			return err
		}},
		{"quarantines-offline", &maintenance.mu, func(ctx context.Context) error {
			_, err := maintenance.ListQuarantines(ctx, DiagnosticQuery{})
			return err
		}},
		{"isolate", &maintenance.mu, func(ctx context.Context) error {
			_, err := maintenance.QuarantineRecord(ctx, QuarantineRequest{Type: RecordTask, Reference: ref, Operator: "tester", Reason: "checked records"}, now)
			return err
		}},
		{"repair", &maintenance.mu, func(ctx context.Context) error {
			_, err := maintenance.RepairRecord(ctx, RepairRequest{ID: ref, Operator: "tester", Reason: "checked records"}, now)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan struct{})
			done := make(chan error, 1)
			tc.lock.Lock()
			go func() {
				close(started)
				done <- tc.run(ctx)
			}()
			<-started
			select {
			case err := <-done:
				tc.lock.Unlock()
				t.Fatalf("operation returned while the lock was held: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				tc.lock.Unlock()
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled operation returned %v", err)
				}
			case <-time.After(time.Second):
				tc.lock.Unlock()
				<-done
				t.Fatal("cancelled operation waited for the owner to release the lock")
			}
		})
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("cancelled operations changed the durable queue: %v", err)
	}
	state, err := backend.Read(t.Context())
	if err != nil || state.Jobs[job.ID].Status != "pending" || state.Jobs[job.ID].Attempts != 0 {
		t.Fatal("a cancelled waiter acquired the job", err)
	}
}

func TestIdleFileClaimChecksDurableSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	queue := testQueue(t, path)
	now := time.Now().UTC()
	in := testInput()
	job, err := queue.Enqueue(t.Context(), in, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := queue.Claim(t.Context(), now); err != nil || ok {
		t.Fatal("early claim", ok, err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, body) {
		t.Fatal("idle poll changed snapshot", err)
	}
	atDue, ok, err := queue.Claim(t.Context(), job.AvailableAt)
	if err != nil || !ok || atDue.ID != job.ID || atDue.Attempts != 1 {
		t.Fatal("claim at availability boundary", ok, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	body, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(body, []byte("example"), []byte("updated"), 1)
	if bytes.Equal(body, changed) {
		t.Fatal("fixture is missing expected value")
	}
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := queue.Claim(t.Context(), job.AvailableAt.Add(time.Second)); ok || !errors.Is(err, ErrConflict) {
		t.Fatal("idle poll accepted changed snapshot", ok, err)
	}
}

func BenchmarkIdlePluginFileClaim(b *testing.B) {
	path := filepath.Join(b.TempDir(), "tasks.json")
	backend, err := NewFileBackend(path)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := backend.Update(b.Context(), func(state *State) error {
		for i := range 512 {
			in := testInput()
			in.Key = fmt.Sprintf("future-%04d", i)
			in.Payload = json.RawMessage(`{"text":"` + strings.Repeat("x", 512) + `"}`)
			id, fp, err := identity(in)
			if err != nil {
				return err
			}
			state.Jobs[id] = newJob(in, id, fp, now.Add(time.Hour))
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	queue := &Queue{Backend: backend}
	b.ReportAllocs()
	for b.Loop() {
		if _, ok, err := queue.Claim(b.Context(), now); ok || err != nil {
			b.Fatal(ok, err)
		}
	}
	b.ReportMetric(float64(info.Size()), "snapshot-B")
}
