package aijobs

import (
	"testing"

	"newpress.local/newpress/internal/plugin"
)

func BenchmarkQueueProjectionSnapshot(b *testing.B) {
	m := plugin.NewManager(b.TempDir())
	if err := m.InstallBundled(plugin.AIProMax); err != nil {
		b.Fatal(err)
	}
	q := New(m)
	if _, err := q.Snapshot(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := q.Snapshot(); err != nil {
			b.Fatal(err)
		}
	}
}
