package verification

import (
	"errors"
	"strconv"
	"testing"
	"time"
)

func challengeBenchmarkService(b *testing.B, mode string) (*Service, PublicConfig) {
	b.Helper()
	store, err := NewStore("")
	if err != nil {
		b.Fatal(err)
	}
	settings := store.Snapshot()
	settings.Enabled = true
	if _, err := store.Save(settings); err != nil {
		b.Fatal(err)
	}
	s := NewService(store)
	c := s.Config("comment", false, "")
	expires := time.Now().Add(time.Hour)
	if mode == "full" || mode == "all-maps-full" {
		for i := range 4096 {
			s.challenges["live-"+strconv.Itoa(i)] = ticket{scene: c.Scene, revision: c.Revision, source: "fixture", expires: expires}
		}
	}
	if mode == "all-maps-full" {
		for i := range 4096 {
			s.receipts["receipt-"+strconv.Itoa(i)] = ticket{expires: expires}
		}
		for i := range 8192 {
			s.used["used-"+strconv.Itoa(i)] = expires
		}
	}
	return s, c
}

func BenchmarkLocalChallengeAdmission(b *testing.B) {
	for _, mode := range []string{"available", "full", "all-maps-full"} {
		b.Run(mode, func(b *testing.B) {
			s, c := challengeBenchmarkService(b, mode)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				ch, err := s.Challenge(c, "source")
				if mode == "available" {
					if err != nil || ch.ID == "" {
						b.Fatal(err)
					}
					delete(s.challenges, hash(ch.ID))
				} else if !errors.Is(err, ErrUnavailable) || ch.ID != "" || ch.Image != "" {
					b.Fatal("full inventory accepted work", err)
				}
			}
		})
	}
}
