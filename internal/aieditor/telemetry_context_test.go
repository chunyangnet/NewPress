package aieditor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestAITelemetryContextCancelsDependencies(t *testing.T) {
	for _, operation := range []string{"record", "report"} {
		for _, boundary := range []string{"configuration", "store"} {
			for _, reason := range []string{"cancel", "deadline"} {
				t.Run(operation+"/"+boundary+"/"+reason, func(t *testing.T) {
					settings, err := NewSettingsStore("")
					if err != nil {
						t.Fatal(err)
					}
					store, err := NewTelemetryStoreContext("", settings.OperationsContext)
					if err != nil {
						t.Fatal(err)
					}
					lock := &settings.mu
					if boundary == "store" {
						lock = &store.mu
					}
					lock.Lock()
					var once sync.Once
					release := func() { once.Do(lock.Unlock) }
					defer release()
					ctx, cancel := context.WithCancel(t.Context())
					if reason == "deadline" {
						cancel()
						ctx, cancel = context.WithTimeout(t.Context(), 80*time.Millisecond)
					}
					defer cancel()
					filter := UsageFilter{Start: "2000-01-01", End: "2100-01-01"}
					done := make(chan error, 1)
					go func() {
						if operation == "record" {
							done <- store.RecordContext(ctx, RequestRecord{Status: "success"})
						} else {
							v, err := store.ReportContext(ctx, filter)
							if v.Start != "" || len(v.Models) != 0 {
								t.Error("cancelled report returned partial projection")
							}
							done <- err
						}
					}()
					select {
					case <-done:
						t.Fatal("operation passed held dependency")
					case <-time.After(20 * time.Millisecond):
					}
					if reason == "cancel" {
						cancel()
					}
					select {
					case err := <-done:
						if err == nil || !errors.Is(err, ctx.Err()) {
							t.Fatal("wrong cancellation result", err)
						}
					case <-time.After(time.Second):
						t.Fatal("telemetry kept cancelled waiter")
					}
					release()
					if store.sequence != 0 || len(store.records) != 0 || len(store.buckets) != 0 {
						t.Fatal("cancelled telemetry mutated usage")
					}
					if err := store.RecordContext(t.Context(), RequestRecord{Status: "cancelled", Kind: "text"}); err != nil {
						t.Fatal(err)
					}
					v, err := store.ReportContext(t.Context(), filter)
					if err != nil || v.Totals.Requests != 1 || v.Totals.Cancelled != 1 {
						t.Fatal("telemetry failed after cancellation", v.Totals, err)
					}
				})
			}
		}
	}
}
