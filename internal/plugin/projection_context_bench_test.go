package plugin

import "testing"

func BenchmarkPluginProjectionLock(b *testing.B) {
	m := NewManager("")
	m.mu.Lock()
	m.mu.Unlock()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.mu.Lock()
		m.mu.Unlock()
	}
}

func BenchmarkPluginProjectionRead(b *testing.B) {
	m := NewManager(b.TempDir())
	if err := m.InstallBundled(AIProMax); err != nil {
		b.Fatal(err)
	}
	for _, op := range []string{"list", "data"} {
		b.Run(op, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if op == "list" {
					if _, err := m.List(); err != nil {
						b.Fatal(err)
					}
				} else if err := m.WithData(AIProMax, false, 0, func(string, uint64) error { return nil }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
