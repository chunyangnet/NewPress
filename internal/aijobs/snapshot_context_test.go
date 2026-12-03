package aijobs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func TestQueueSnapshotContextCancelsLifecycleWait(t *testing.T) {
	for _, phase := range []string{"before", "waiting", "deadline"} {
		t.Run(phase, func(t *testing.T) {
			q, m := testQueue(t)
			if err := q.Enqueue(snapshot(t, q).Epoch, plan(), time.Now()); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, q)
			entered, gate, stopped := make(chan string, 1), make(chan struct{}), make(chan error, 1)
			var once sync.Once
			release := func() { once.Do(func() { close(gate) }) }
			defer release()
			go func() {
				stopped <- m.WithData(plugin.AIProMax, true, 0, func(dir string, _ uint64) error {
					entered <- filepath.Join(dir, "writing-queue.json")
					<-gate
					return nil
				})
			}()
			var file string
			select {
			case file = <-entered:
			case <-time.After(time.Second):
				t.Fatal("holder did not start")
			}
			beforeBytes, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			want := context.Canceled
			if phase == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(t.Context(), 75*time.Millisecond)
				want = context.DeadlineExceeded
			}
			defer cancel()
			if phase == "before" {
				cancel()
			}
			done := make(chan error, 1)
			go func() {
				state, err := q.SnapshotContext(ctx)
				if !reflect.DeepEqual(state, State{}) {
					t.Error("cancelled snapshot exposed queue")
				}
				done <- err
			}()
			if phase == "waiting" {
				select {
				case err := <-done:
					t.Fatalf("read escaped held lifecycle lock: %v", err)
				case <-time.After(25 * time.Millisecond):
				}
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatal("snapshot lost cancellation", err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled snapshot waited for lifecycle owner")
			}
			release()
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("holder did not exit")
			}
			after, err := q.SnapshotContext(t.Context())
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("retry changed jobs or revisions", err)
			}
			afterBytes, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(beforeBytes, afterBytes) {
				t.Fatal("cancelled read wrote queue", err)
			}
		})
	}
}

func TestQueueSnapshotContextRecoveryAfterCancellation(t *testing.T) {
	q, m := testQueue(t)
	p := plan()
	p.Topics = p.Topics[:1]
	if err := q.Enqueue(snapshot(t, q).Epoch, p, time.Now()); err != nil {
		t.Fatal(err)
	}
	var file string
	if err := m.WithData(plugin.AIProMax, true, 0, func(dir string, _ uint64) error {
		file = filepath.Join(dir, "writing-queue.json")
		state := q.state
		state.Jobs = append([]Job(nil), state.Jobs...)
		state.Jobs[0].Status = "running"
		state.Jobs[0].Attempts = 1
		return plugin.WritePrivate(file, state)
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	reopened := New(m)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := reopened.SnapshotContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) || reopened.generation != 0 {
		t.Fatal("cancelled snapshot published recovery", err)
	}
	recovered, err := reopened.SnapshotContext(t.Context())
	if err != nil || len(recovered.Jobs) != 1 || recovered.Jobs[0].Status != "interrupted" || recovered.Jobs[0].Attempts != 1 {
		t.Fatal("recovery lost interrupted claim", err)
	}
	again, err := reopened.SnapshotContext(t.Context())
	if err != nil || !reflect.DeepEqual(recovered, again) {
		t.Fatal("recovery advanced twice", err)
	}
}

func TestQueueSnapshotContextDoesNotExposeMutableState(t *testing.T) {
	q, m := testQueue(t)
	if err := q.Enqueue(snapshot(t, q).Epoch, plan(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := m.WithData(plugin.AIProMax, true, 0, func(string, uint64) error {
		q.state.Schedules = []Schedule{{Titles: []string{"saved"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, err := q.SnapshotContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	before.Jobs[0].Topic = "changed"
	before.Schedules[0].Titles[0] = "changed"
	after, err := q.SnapshotContext(t.Context())
	if err != nil || after.Jobs[0].Topic == "changed" || after.Schedules[0].Titles[0] != "saved" || len(after.Receipts) != 0 {
		t.Fatal("snapshot retained mutable private state", err)
	}
}
