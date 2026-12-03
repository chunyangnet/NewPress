package virtualcurrency

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// Exercise the adverse distribution as well: all historical rewards belong to
// the caller, and a new check-in has no receipt to replay. Its user scan and
// global budget scan remain linear in this distribution.
func BenchmarkCurrencyLimitDenseCheckIn(b *testing.B) {
	for _, backend := range []string{"memory", "file"} {
		for _, size := range []int{100, 5000, 50000} {
			b.Run(fmt.Sprintf("%s/n=%d", backend, size), func(b *testing.B) {
				s, _ := limitFixture(b, backend, func(f *limitLedgerBuilder, now time.Time) {
					for i := 0; i < size; i++ {
						f.reward(b, 2, 1, RewardPublication, now)
					}
				})
				in := RewardInput{UserID: 2, Kind: RewardCheckIn, ExpectedVersion: 1, RequestID: "limit-benchmark-checkin"}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := s.Reward(context.Background(), in); !errors.Is(err, ErrRewardLimit) {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
