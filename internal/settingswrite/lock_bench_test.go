package settingswrite

import (
	"sync"
	"testing"
)

func BenchmarkSettingsReadLock(b *testing.B) {
	b.Run("sync", func(b *testing.B) {
		var m sync.RWMutex
		b.ReportAllocs()
		for b.Loop() {
			m.RLock()
			m.RUnlock()
		}
	})
	b.Run("contextual", func(b *testing.B) {
		var m RWMutex
		m.RLock()
		m.RUnlock()
		ctx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			if err := m.RLockContext(ctx); err != nil {
				b.Fatal(err)
			}
			m.RUnlock()
		}
	})
}
