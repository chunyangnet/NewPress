package aijobs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func TestWorkerShutdownDuringCompletion(t *testing.T) {
	for _, held := range []bool{false, true} {
		name := "lock_available"
		if held {
			name = "lock_held"
		}
		t.Run(name, func(t *testing.T) {
			q, m := testQueue(t)
			p := plan()
			p.Topics = p.Topics[:1]
			now := time.Now().UTC()
			if err := q.Enqueue(snapshot(t, q).Epoch, p, now); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started, done := make(chan struct{}), make(chan error, 1)
			go func() {
				_, err := q.step(ctx, now, func(ctx context.Context, _ Job) (string, error) {
					close(started)
					<-ctx.Done()
					return "", ctx.Err()
				})
				done <- err
			}()
			<-started
			if held {
				var stopErr error
				err := m.WithData(plugin.AIProMax, true, 0, func(string, uint64) error {
					cancel()
					select {
					case stopErr = <-done:
						return nil
					case <-time.After(3 * time.Second):
						return errors.New("shutdown waited for the lifecycle lock after the model stopped")
					}
				})
				if err != nil {
					<-done // The failed bound released the lock. Join the old worker before cleaning up.
					t.Fatal(err)
				}
				if !errors.Is(stopErr, context.Canceled) {
					t.Fatalf("shutdown error = %v", stopErr)
				}
			} else {
				cancel()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if got := snapshot(t, q).Jobs[0].Status; got != "interrupted" {
					t.Fatalf("shutdown with available storage left job %q", got)
				}
			}
			reopened := New(m)
			ran, err := reopened.step(t.Context(), now, func(context.Context, Job) (string, error) {
				t.Fatal("restart issued a second model request")
				return "", nil
			})
			job := snapshot(t, reopened).Jobs[0]
			if ran || err != nil || job.Status != "interrupted" || job.Attempts != 1 || job.Version != 3 {
				t.Fatalf("recovered status=%s attempts=%d version=%d ran=%v err=%v", job.Status, job.Attempts, job.Version, ran, err)
			}
		})
	}
}

func TestWorkerInterruptionDuringResultLockWaitPreservesCompletedResult(t *testing.T) {
	q, m := testQueue(t)
	p := plan()
	p.Topics = p.Topics[:1]
	now := time.Now().UTC()
	if err := q.Enqueue(snapshot(t, q).Epoch, p, now); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, generated := make(chan struct{}), make(chan struct{})
	finishModel := make(chan struct{})
	var once sync.Once
	releaseModel := func() { once.Do(func() { close(finishModel) }) }
	defer releaseModel()
	done := make(chan error, 1)
	go func() {
		_, err := q.step(ctx, now, func(context.Context, Job) (string, error) {
			close(started)
			<-finishModel
			close(generated)
			return "completed result", nil
		})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("claim returned before generation: %v", err)
	}
	err := m.WithData(plugin.AIProMax, true, 0, func(string, uint64) error {
		releaseModel()
		<-generated
		select {
		case err := <-done:
			t.Fatalf("completion escaped the held lock: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		cancel()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	job := snapshot(t, New(m)).Jobs[0]
	if job.Status != "succeeded" || job.Result != "completed result" || job.Version != 3 || job.Attempts != 1 {
		t.Fatalf("lost completed result after shutdown: %+v", job)
	}
}
