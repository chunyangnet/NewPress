package aijobs

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func TestWorkerCancelledBeforeClaimPreservesQueuedJob(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name := "cancelled"
		if deadline {
			name = "expired"
		}
		t.Run(name, func(t *testing.T) {
			q, _ := testQueue(t)
			epoch := snapshot(t, q).Epoch
			p := plan()
			p.Topics = p.Topics[:1]
			now := time.Now().UTC()
			if err := q.Enqueue(epoch, p, now); err != nil {
				t.Fatal(err)
			}
			before := queueBytes(t, q)
			ctx, cancel := context.WithCancel(t.Context())
			want := context.Canceled
			if deadline {
				cancel()
				ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
				want = context.DeadlineExceeded
			}
			cancel()
			calls := 0
			ran, err := q.step(ctx, now, func(context.Context, Job) (string, error) { calls++; return "should not run", nil })
			if ran || !errors.Is(err, want) || calls != 0 {
				t.Fatalf("cancelled claim: ran=%v calls=%d err=%v", ran, calls, err)
			}
			if !bytes.Equal(before, queueBytes(t, q)) {
				t.Fatal("cancelled claim changed durable queue")
			}
			job := snapshot(t, q).Jobs[0]
			if job.Status != "queued" || job.Attempts != 0 || job.Version != 1 {
				t.Fatal(job)
			}
			ran, err = q.step(t.Context(), now, func(context.Context, Job) (string, error) { calls++; return "saved result", nil })
			if !ran || err != nil || calls != 1 || snapshot(t, q).Jobs[0].Status != "succeeded" {
				t.Fatal("cancelled claim consumed later work", ran, calls, err)
			}
		})
	}
}

func TestWorkerAdmissionCancellationDoesNotWaitForLifecycleLock(t *testing.T) {
	q, m := testQueue(t)
	now := time.Now().UTC()
	if err := q.Enqueue(snapshot(t, q).Epoch, plan(), now); err != nil {
		t.Fatal(err)
	}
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
	defer cancel()
	done := make(chan error, 1)
	go func() {
		ran, err := q.step(ctx, now, func(context.Context, Job) (string, error) {
			t.Error("cancelled worker invoked model")
			return "unexpected", nil
		})
		if ran {
			t.Error("cancelled worker consumed a job")
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("worker escaped lifecycle lock: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("worker lost cancellation: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancelled worker remained blocked on lifecycle lock")
	}
	release()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("lifecycle holder did not exit")
	}
	after := snapshot(t, q)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("cancelled worker changed queue state")
	}
}

func TestWorkerDisableAfterClaimPersistsInterrupted(t *testing.T) {
	q, m := testQueue(t)
	now := time.Now().UTC()
	if err := q.Enqueue(snapshot(t, q).Epoch, plan(), now); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	runDone := make(chan struct {
		ran bool
		err error
	}, 1)
	go func() {
		ran, err := q.step(t.Context(), now, func(ctx context.Context, _ Job) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		})
		runDone <- struct {
			ran bool
			err error
		}{ran, err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start model admission")
	}
	if err := m.SetEnabled(plugin.AIProMax, false); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-runDone:
		if !result.ran || !errors.Is(result.err, plugin.ErrInactive) {
			t.Fatalf("disabled worker returned ran=%v err=%v", result.ran, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disabled worker did not unwind")
	}
	state, err := q.SnapshotContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Jobs) != 2 || state.Jobs[0].Status != "interrupted" {
		t.Fatalf("disabled worker left a running claim: %+v", state.Jobs)
	}
	if state.Jobs[0].Problem == "" {
		t.Fatal("interrupted claim lost its recovery message")
	}
}

func TestWorkerLeaseAdmissionCancellationPersistsInterrupted(t *testing.T) {
	q, _ := testQueue(t)
	now := time.Now().UTC()
	if err := q.Enqueue(snapshot(t, q).Epoch, plan(), now); err != nil {
		t.Fatal(err)
	}
	runModel := false
	ran, err := q.stepWithLease(t.Context(), now, func(context.Context, Job) (string, error) {
		runModel = true
		return "unexpected", nil
	}, func(context.Context, string, uint64) (context.Context, error) {
		return nil, context.Canceled
	})
	if !ran || !errors.Is(err, context.Canceled) || runModel {
		t.Fatalf("lease cancellation ran=%v err=%v model=%v", ran, err, runModel)
	}
	state, err := q.SnapshotContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Jobs) != 2 || state.Jobs[0].Status != "interrupted" || state.Jobs[0].Problem == "" {
		t.Fatalf("lease cancellation left an invalid claim: %+v", state.Jobs)
	}
	if state.Jobs[0].Attempts != 1 {
		t.Fatalf("lease cancellation changed attempt count: %+v", state.Jobs[0])
	}
}
