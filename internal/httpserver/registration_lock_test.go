package httpserver

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type registrationAfterAcquireContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *registrationAfterAcquireContext) Err() error {
	c.checks++
	if c.checks == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestRegistrationMutexCanceledAcquisitionReleasesPermit(t *testing.T) {
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			var mu registrationMutex
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := context.Context(parent)
			if when == "before" {
				cancel()
			} else {
				ctx = &registrationAfterAcquireContext{Context: parent, cancel: cancel}
			}
			if err := mu.LockContext(ctx); !errors.Is(err, context.Canceled) {
				t.Fatal("canceled acquisition succeeded", err)
			}
			live, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			if err := mu.LockContext(live); err != nil {
				t.Fatal("canceled acquisition leaked its permit", err)
			}
			mu.Unlock()
		})
	}
}

func TestRegistrationMutexConcurrentInitializationAndExclusion(t *testing.T) {
	var mu registrationMutex
	var inside, violations atomic.Int32
	var workers sync.WaitGroup
	value := 0
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 32 {
		workers.Go(func() {
			for range 64 {
				if err := mu.LockContext(ctx); err != nil {
					t.Error(err)
					return
				}
				if inside.Add(1) != 1 {
					violations.Add(1)
				}
				value++
				inside.Add(-1)
				mu.Unlock()
			}
		})
	}
	workers.Wait()
	if violations.Load() != 0 || value != 32*64 {
		t.Fatal("overlapping runtime ownership or lost updates", violations.Load(), value)
	}
}

func TestRegistrationMutexCancelAndReleaseRace(t *testing.T) {
	for range 100 {
		var mu registrationMutex
		mu.Lock()
		ctx, cancel := context.WithCancel(t.Context())
		start := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			<-start
			err := mu.LockContext(ctx)
			if err == nil {
				mu.Unlock()
			}
			done <- err
		}()
		canceled := make(chan struct{})
		go func() { <-start; cancel(); close(canceled) }()
		close(start)
		mu.Unlock()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("cancel/release race stranded a waiter")
		}
		<-canceled
		live, stop := context.WithTimeout(t.Context(), time.Second)
		err := mu.LockContext(live)
		stop()
		if err != nil {
			t.Fatal("cancel/release race leaked a permit", err)
		}
		mu.Unlock()
	}
}
