package pluginjobs

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestFindFanoutDropsReceiptWhenReadIsCancelled(t *testing.T) {
	queue, _, now := taskReadFixture(t, 1, false)
	event := Event{Key: "published", Kind: "content.published", ObjectID: 1, Version: 1, At: now}
	if _, err := queue.FreezeFanout(t.Context(), event, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queue.Backend = readBoundaryBackend{Backend: queue.Backend, after: cancel}
	receipt, found, err := queue.FindFanout(ctx, event)
	if !errors.Is(err, context.Canceled) || found || receipt.Event.Key != "" {
		t.Fatalf("cancelled lookup returned found=%v, key=%q, error=%v", found, receipt.Event.Key, err)
	}
}

func BenchmarkFileFanoutLookup(b *testing.B) {
	queue, _, now := taskReadFixture(b, 512, true)
	present := Event{Key: "published", Kind: "content.published", ObjectID: 1, Version: 1, At: now}
	subs := []Subscription{{Plugin: "subscriber", Epoch: strings.Repeat("a", 64), Since: now, ActorID: 1}}
	if _, err := queue.FreezeFanout(b.Context(), present, subs); err != nil {
		b.Fatal(err)
	}
	missing := present
	missing.Key = "next-event"
	for _, tc := range []struct {
		name  string
		event Event
		found bool
	}{{"hit", present, true}, {"miss", missing, false}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, found, err := queue.FindFanout(b.Context(), tc.event)
				if err != nil || found != tc.found {
					b.Fatal(found, err)
				}
			}
		})
	}
}
