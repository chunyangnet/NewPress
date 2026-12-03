package virtualcurrency

import (
	"context"
	"testing"
)

// Each request owns a new cancelable context. Warm-context benchmarks alone
// would miss the first Done call lazily allocating the cancellation channel.
func BenchmarkCurrencyFreshContext(b *testing.B) {
	s := lookupLedger(b, "memory", 100)
	b.Run("balance", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			ctx, cancel := context.WithCancel(context.Background())
			balance, err := s.Balance(ctx, 1)
			cancel()
			if err != nil || balance != 90 {
				b.Fatal(balance, err)
			}
		}
	})
	b.Run("wallet", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			ctx, cancel := context.WithCancel(context.Background())
			wallet, err := s.Wallet(ctx, 2, 0, MaxHistoryPage)
			cancel()
			if err != nil || wallet.Balance != 10 || len(wallet.Entries) != 1 {
				b.Fatal(wallet, err)
			}
		}
	})
}
