package media

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

// Steady-state in-memory costs. The empty callback excludes real session-store
// access, and duplicate uploads still stage and verify their input each time.
func BenchmarkMediaWorkAuthority(b *testing.B) {
	for _, operation := range []string{"duplicate-upload", "process-small"} {
		for _, mode := range []string{"trusted", "empty-access"} {
			b.Run(operation+"/"+mode, func(b *testing.B) {
				m, err := NewManager("")
				if err != nil {
					b.Fatal(err)
				}
				ctx := context.Background()
				if mode == "empty-access" {
					ctx = WithWriteAccess(ctx, func(context.Context) error { return nil })
				}
				payload := []byte("%PDF-1.7\n" + strings.Repeat("data", 2048) + "\n%%EOF\n")
				if operation == "process-small" {
					payload = imageFixture(b, false)
				}
				input := UploadInput{Filename: "bench"}
				item, err := m.Upload(ctx, bytes.NewReader(payload), input, 1<<20)
				if err != nil {
					b.Fatal(err)
				}
				if operation == "process-small" {
					item, err = m.ProcessImage(ctx, item.ID, item.Version, ImageInput{50, 50})
					if err != nil {
						b.Fatal(err)
					}
				}
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					if operation == "duplicate-upload" {
						_, err = m.Upload(ctx, bytes.NewReader(payload), input, 1<<20)
						if !errors.Is(err, ErrDuplicate) {
							b.Fatal(err)
						}
					} else {
						item, err = m.ProcessImage(ctx, item.ID, item.Version, ImageInput{50, 50})
						if err != nil {
							b.Fatal(err)
						}
					}
				}
			})
		}
	}
}
