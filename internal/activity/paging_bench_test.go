package activity

import (
	"fmt"
	"testing"
	"time"
)

func BenchmarkPendingAfterPage(b *testing.B) {
	now := time.Unix(1, 0)
	for _, sample := range []struct {
		name       string
		count, due int
		after      string
	}{
		{"empty", 0, 0, ""}, {"after-end", 2048, 2048, "key:9999"},
		{"one-due", 2048, 1, ""}, {"reverse-full", 2048, 2048, ""},
	} {
		b.Run(sample.name, func(b *testing.B) {
			events := make([]Event, sample.count)
			for i := range events {
				due := now
				if i >= sample.due {
					due = now.Add(time.Hour)
				}
				events[i] = Event{Key: fmt.Sprintf("key:%04d", len(events)-i), Due: due}
			}
			b.ReportAllocs()
			for b.Loop() {
				got := PendingAfter(events, now, 50, sample.after)
				if sample.after == "" && len(got) != min(50, sample.due) || sample.after != "" && len(got) != 0 {
					b.Fatal(len(got))
				}
			}
		})
	}
}
