package announcement

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func BenchmarkPublicNoticesRepeatedSnapshot(b *testing.B) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, size := range []int{1, 150} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			state := initial()
			for range size {
				state.Items = append(state.Items, Item{ID: state.NextID, Title: "Public notice", Body: strings.Repeat("abcd", 256), Published: true, Date: now})
				state.NextID++
			}
			state.Revision = revision(state)
			raw, err := json.Marshal(state)
			if err != nil {
				b.Fatal(err)
			}
			path := filepath.Join(b.TempDir(), "announcements.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				b.Fatal(err)
			}
			store, err := NewFileStore(path)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				snapshot, err := store.Snapshot(b.Context())
				if err != nil || len(Public(snapshot, now)) != size {
					b.Fatal(err)
				}
			}
		})
	}
}
