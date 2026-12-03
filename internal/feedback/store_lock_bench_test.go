package feedback

import (
	"context"
	"testing"
	"time"
)

func BenchmarkFeedbackStoreReads(b *testing.B) {
	store, err := NewFileStore("")
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	settings := Defaults()
	if _, err := store.Apply(ctx, "bench", Actor{ID: 1, Admin: true}, Command{Action: "create", Key: "bench-feedback-create", Settings: &settings}, time.Now()); err != nil {
		b.Fatal(err)
	}
	b.Run("Ready", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := store.Ready(ctx); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Get", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := store.Get(ctx, "bench"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// Measures complete in-memory Apply work. The resolver has no session I/O;
// these numbers describe local wrapper cost, not HTTP endpoint latency.
func BenchmarkFeedbackStoreWriteAuthority(b *testing.B) {
	for _, guarded := range []bool{false, true} {
		name := "trusted"
		if guarded {
			name = "guarded"
		}
		b.Run(name, func(b *testing.B) {
			store, err := NewFileStore("")
			if err != nil {
				b.Fatal(err)
			}
			ctx := context.Background()
			now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			settings := Defaults()
			owner := Actor{ID: 1, Roles: []string{"administrator"}, Admin: true}
			if _, err := store.Apply(ctx, "bench", owner, Command{Action: "create", Key: "bench-feedback-create", Settings: &settings}, now); err != nil {
				b.Fatal(err)
			}
			before := store.boards["bench"]
			cmd := Command{Action: "submit", Key: "bench-feedback-submit", Version: 1, Title: "Feedback item", Body: "Feedback body", Kind: "issue"}
			if guarded {
				ctx = WithWriteActor(ctx, func(context.Context) (Actor, error) { return owner, nil })
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				store.boards["bench"] = before
				if _, err := store.Apply(ctx, "bench", owner, cmd, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
