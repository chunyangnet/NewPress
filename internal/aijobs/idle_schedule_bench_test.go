package aijobs

import (
	"fmt"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func BenchmarkIdleScheduleTick(b *testing.B) {
	m := plugin.NewManager(b.TempDir())
	if err := m.InstallBundled(plugin.AIProMax); err != nil {
		b.Fatal(err)
	}
	if err := m.SetEnabled(plugin.AIProMax, true); err != nil {
		b.Fatal(err)
	}
	q := New(m)
	st, err := q.Snapshot()
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now().UTC()
	p := plan()
	p.Start = now.Add(time.Hour)
	p.Topics = make([]string, MaxTopics)
	for i := range p.Topics {
		p.Topics[i] = fmt.Sprintf("queued topic %d", i)
	}
	for i := range MaxJobs / MaxTopics {
		p.Key = fmt.Sprintf("idle-schedule-batch-%d", i)
		if err := q.Enqueue(st.Epoch, p, now); err != nil {
			b.Fatal(err)
		}
	}
	if err := q.Schedule(st.Epoch, Schedule{ID: "idle-schedule-001", Brief: "next hour", Language: "zh-CN", Destination: "pending", Hours: 1, Remaining: 1, Next: p.Start}, false); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := q.tickSchedulesContext(b.Context(), now); err != nil {
			b.Fatal(err)
		}
	}
}
