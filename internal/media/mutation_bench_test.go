package media

import (
	"context"
	"strings"
	"sync"
	"testing"
)

func BenchmarkMediaMutationLock(b *testing.B) {
	b.Run("sync-read-control", func(b *testing.B) {
		var mu sync.RWMutex
		b.ReportAllocs()
		for b.Loop() {
			mu.RLock()
			mu.RUnlock()
		}
	})
	b.Run("context-read", func(b *testing.B) {
		var mu storeRWMutex
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			if err := mu.RLockContext(ctx); err != nil {
				b.Fatal(err)
			}
			mu.RUnlock()
		}
	})
	b.Run("context-write", func(b *testing.B) {
		var mu storeRWMutex
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			if err := mu.LockContext(ctx); err != nil {
				b.Fatal(err)
			}
			mu.Unlock()
		}
	})
}

func BenchmarkMediaMutationUpdate(b *testing.B) {
	for _, mode := range []string{"trusted", "empty-access"} {
		b.Run(mode, func(b *testing.B) {
			m, err := NewManager("")
			if err != nil {
				b.Fatal(err)
			}
			ctx := context.Background()
			item, err := m.Upload(ctx, strings.NewReader("%PDF-1.7\n%%EOF\n"), UploadInput{Filename: "bench.pdf"}, 8192)
			if err != nil {
				b.Fatal(err)
			}
			if mode == "empty-access" {
				ctx = WithWriteAccess(ctx, func(context.Context) error { return nil })
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				item, err = m.UpdateContext(ctx, item.ID, item.Version, UpdateInput{Title: "Changed"})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
