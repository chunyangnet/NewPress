package shop

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Isolate list projection from disk I/O, serialization, and full-state validation.
type couponBenchmarkBackend struct {
	Backend
	state State
}

func (b couponBenchmarkBackend) Read(context.Context) (State, error) { return b.state, nil }

func BenchmarkShopCouponListDense(b *testing.B) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	state := InitialState()
	for i := 0; i < 250; i++ {
		state.Coupons = append(state.Coupons, Coupon{Code: fmt.Sprintf("V%03d", i), Title: "Books", Kind: "fixed", Value: 10, Currency: "CNY", Enabled: true, PerUserLimit: 1, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)})
	}
	for i := 0; i < 10000; i++ {
		id := fmt.Sprintf("sc_%d", i)
		state.Claims[id] = CouponClaim{ID: id, Code: state.Coupons[i%len(state.Coupons)].Code, UserID: int64(i/len(state.Coupons) + 1), Status: "available", ClaimedAt: now}
	}
	s := Service{Backend: couponBenchmarkBackend{state: state}, Now: func() time.Time { return now }}
	b.ReportAllocs()
	for b.Loop() {
		options, err := s.CouponList(b.Context(), 4, false)
		if err != nil || len(options) != 250 || options[0].ClaimCount != 40 || options[0].UserClaimCount != 1 {
			b.Fatal("incorrect coupon counts", err)
		}
	}
}
