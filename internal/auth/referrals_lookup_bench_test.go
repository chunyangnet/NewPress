package auth

import (
	"fmt"
	"testing"
)

// The lookup trades an in-memory derived map and startup hashing for avoiding
// repeated scans. Measure whole-file reopen separately from per-request lookup.
func BenchmarkFileReferralLookupReopen(b *testing.B) {
	hash, err := HashPassword("Referral reopen benchmark password 2026")
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{1, 1000, 10000} {
		b.Run(fmt.Sprintf("owners=%d", size), func(b *testing.B) {
			s, _ := referralLookupStore(b, hash, size, false)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				reopened, err := NewFileUserStore(s.path)
				if err != nil || len(reopened.users) != size {
					b.Fatal("reopen failed", err)
				}
			}
		})
	}
}
