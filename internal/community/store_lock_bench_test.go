package community

import (
	"context"
	"strings"
	"testing"
	"time"
)

func BenchmarkCommunityLockReady(b *testing.B) {
	s, err := NewFileStore("")
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Ready(ctx); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := s.Ready(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCommunityLockGet(b *testing.B) {
	s, err := NewFileStore("")
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	_, err = s.Apply(ctx, "bench", Actor{ID: 1, Admin: true}, Command{Action: "create", Key: "bench-circle-create", Name: "Private circle", JoinPolicy: "open", Visibility: "members", OwnerID: 1}, time.Now())
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := s.Get(ctx, "bench"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCommunityAttachmentRead(b *testing.B) {
	f, err := NewFiles("")
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	file, err := f.Stage(ctx, "bench", "bench-file-read-0001", 1, "note.txt", strings.NewReader(strings.Repeat("x", 1024)))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(1024)
	b.ResetTimer()
	for b.Loop() {
		if _, err := f.Read(ctx, file); err != nil {
			b.Fatal(err)
		}
	}
}
