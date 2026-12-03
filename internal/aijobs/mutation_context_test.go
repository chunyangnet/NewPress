package aijobs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func TestQueueEnqueueContextCancelsLifecycleWait(t *testing.T) {
	q, m := testQueue(t)
	before := snapshot(t, q)
	entered, gate, stopped := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()
	go func() {
		stopped <- m.WithData(plugin.AIProMax, true, 0, func(string, uint64) error {
			close(entered)
			<-gate
			return nil
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("lifecycle holder did not start")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- q.EnqueueContext(ctx, before.Epoch, plan(), time.Now().UTC()) }()
	select {
	case err := <-done:
		t.Fatalf("enqueue escaped held lifecycle lock: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("enqueue lost cancellation: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancelled enqueue remained blocked on lifecycle lock")
	}
	release()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	after := snapshot(t, q)
	if before.Epoch != after.Epoch || len(after.Jobs) != 0 || after.ControlVersion != before.ControlVersion {
		t.Fatalf("cancelled enqueue changed queue state: before=%+v after=%+v", before, after)
	}
}

func TestQueueRunCancellationInterruptsScheduleLifecycleWait(t *testing.T) {
	q, m := testQueue(t)
	entered, gate, stopped := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()
	go func() {
		stopped <- m.WithData(plugin.AIProMax, true, 0, func(string, uint64) error {
			close(entered)
			<-gate
			return nil
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("lifecycle holder did not start")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		q.Run(ctx, func(context.Context) (bool, error) { return true, nil }, func(context.Context, Job) (string, error) {
			t.Error("cancelled queue run invoked model")
			return "unexpected", nil
		})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("queue run escaped held lifecycle lock")
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancelled queue run remained blocked on schedule lifecycle lock")
	}
	release()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}

func TestQueueRunCancellationStopsAllowedContextWait(t *testing.T) {
	q, _ := testQueue(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		q.Run(ctx, func(allowedCtx context.Context) (bool, error) {
			<-allowedCtx.Done()
			return false, allowedCtx.Err()
		}, func(context.Context, Job) (string, error) {
			t.Error("cancelled queue run invoked model")
			return "unexpected", nil
		})
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancelled queue run remained blocked in module admission")
	}
}
