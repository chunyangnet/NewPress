package media

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestMediaReadContextLeavesHeldLock(t *testing.T) {
	for _, operation := range []string{"list", "snapshot-cached", "snapshot-rebuild", "snapshot-upgrade"} {
		for _, preCancelled := range []bool{false, true} {
			name := "waiting"
			if preCancelled {
				name = "entry"
			}
			t.Run(operation+"/"+name, func(t *testing.T) {
				m := mediaReadFixture(t, 20)
				before := m.Snapshot()
				if operation == "snapshot-rebuild" || operation == "snapshot-upgrade" {
					m.snapshot = nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if preCancelled {
					cancel()
				}
				unlock := m.mu.Unlock
				if operation == "snapshot-upgrade" {
					// The first shared lock succeeds; rebuilding must then wait
					// for this existing reader before taking the exclusive lock.
					m.mu.RLock()
					unlock = m.mu.RUnlock
				} else {
					m.mu.Lock()
				}
				done := make(chan error, 1)
				go func() {
					var err error
					if operation == "list" {
						_, err = m.ListContext(ctx, Query{})
					} else {
						_, err = m.SnapshotContext(ctx)
					}
					done <- err
				}()
				if !preCancelled {
					deadline := time.Now().Add(3 * time.Second)
					for m.mu.permits.TryAcquire(0) {
						if time.Now().After(deadline) {
							unlock()
							t.Fatal("reader never queued")
						}
						time.Sleep(time.Millisecond)
					}
					cancel()
				}
				var err error
				returned := false
				select {
				case err = <-done:
					returned = true
				case <-time.After(250 * time.Millisecond):
				}
				unlock()
				if !returned {
					t.Error("cancelled read stayed behind the storage lock")
					select {
					case err = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("reader did not recover")
					}
				}
				if !errors.Is(err, context.Canceled) {
					t.Error("cancellation lost", err)
				}
				if !reflect.DeepEqual(before, m.Snapshot()) {
					t.Error("read altered the library")
				}
			})
		}
	}
}

func BenchmarkMediaReadContext(b *testing.B) {
	m := mediaReadFixture(b, 10000)
	m.Snapshot()
	for _, operation := range []string{"snapshot", "list", "search"} {
		b.Run(operation, func(b *testing.B) {
			ctx, cancel := context.WithCancel(b.Context())
			defer cancel()
			q := Query{Limit: 24}
			if operation == "search" {
				q.Search = "Image 1"
			}
			b.ReportAllocs()
			for b.Loop() {
				var err error
				if operation == "snapshot" {
					_, err = m.SnapshotContext(ctx)
				} else {
					_, err = m.ListContext(ctx, q)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
