package commerce

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/payment"
	"newpress.local/newpress/internal/resources"
)

var commerceSnapshotSink State

func benchmarkCommerceState(b *testing.B, count, reviews int) State {
	b.Helper()
	state := InitialState()
	state.Settings.Channels = []Channel{{Key: "gateway", Name: "Benchmark gateway", Provider: "epay", Currency: "CNY", Enabled: true, SealedConfig: "benchmark-ciphertext"}}
	state.Settings.Products = []Product{{Key: "credit", Title: "Benchmark credit", Kind: "recharge", Currency: "CNY", Price: 100, TargetCurrency: "main", Credit: 100}}
	state.Settings.Exchanges = []Exchange{{Key: "main-bonus", Title: "Benchmark exchange", From: "main", To: "bonus", FromUnits: 100, ToUnits: 3, Minimum: 100, Maximum: 10000}}
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	deadline := now.Add(24 * time.Hour)
	for i := range count {
		o := Order{
			ID: fmt.Sprintf("np_%028x", i+1), UserID: 2, RequestID: fmt.Sprintf("benchmark-order-%06d", i),
			Fingerprint: fmt.Sprintf("benchmark-fingerprint-%06d", i), Kind: "recharge", Title: "Benchmark order", Product: "credit",
			Channel: "gateway", Provider: "epay", PaymentScope: "benchmark", SealedConfig: "benchmark-ciphertext",
			Status: "completed", Amount: 100, Currency: "CNY", Precision: 2, TargetCurrency: "main", TargetPrecision: 2, Credit: 100,
			Checkout:      payment.Checkout{ProviderOrderID: fmt.Sprintf("provider-%06d", i), Method: "POST", URL: "https://checkout.example/benchmark", Fields: map[string]string{"signed_order": fmt.Sprintf("benchmark-%06d", i)}},
			TransactionID: fmt.Sprintf("transaction-%06d", i), CreditEntry: int64(i + 1), SettingsVersion: 1,
			CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour), PaidAt: now, CompletedAt: now,
		}
		if i < reviews {
			o.Kind, o.Product, o.Status, o.ErrorCode = "shop", "shop", "review", "refund_requires_reconciliation"
			o.ShopOrder, o.ShopInstallment, o.ShopSettled = fmt.Sprintf("benchmark-shop-%06d", i), 1, true
			o.CreditEntry, o.Credit, o.TargetCurrency = 0, 0, ""
		} else if i%10 == 0 {
			terms := resources.PurchaseTerms{PostID: int64(i + 1), Resource: "bundle", Variant: "full", Condition: "payment", Kind: "payment", Currency: "CNY", Amount: 100, EndsAt: &deadline}
			o.Kind, o.Product, o.CreditEntry = "resource", "resource", 0
			o.ResourceTerms, o.ResourceKey, o.ResourceDeadline = &terms, terms.LegacyKey(), deadline
			o.ResourceURL = "/posts/benchmark#resource-bundle"
		}
		state.Orders[o.ID] = o
	}
	if err := ValidateState(state); err != nil {
		b.Fatal(err)
	}
	return state
}

func benchmarkCommerceBackend(b *testing.B, count, reviews int, disk bool) *FileBackend {
	b.Helper()
	path := ""
	if disk {
		path = filepath.Join(b.TempDir(), "commerce.json")
	}
	backend, err := NewFileBackend(path)
	if err != nil {
		b.Fatal(err)
	}
	state := benchmarkCommerceState(b, count, reviews)
	if err := backend.Update(b.Context(), func(st *State) error { *st = state; return nil }); err != nil {
		b.Fatal(err)
	}
	return backend
}

func BenchmarkCommerceFileSnapshots(b *testing.B) {
	for _, count := range []int{100, 1000} {
		for _, disk := range []bool{false, true} {
			storage := "memory"
			if disk {
				storage = "disk"
			}
			b.Run(fmt.Sprintf("Read/%s/%d", storage, count), func(b *testing.B) {
				backend := benchmarkCommerceBackend(b, count, 0, disk)
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					state, err := backend.Read(b.Context())
					if err != nil {
						b.Fatal(err)
					}
					commerceSnapshotSink = state
				}
			})
			b.Run(fmt.Sprintf("Update/%s/%d", storage, count), func(b *testing.B) {
				backend := benchmarkCommerceBackend(b, count, 0, disk)
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					if err := backend.Update(b.Context(), func(st *State) error { st.Settings.Version++; return nil }); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

type benchmarkRecoveryBackend struct {
	Backend
	commits int
}

func (b *benchmarkRecoveryBackend) Update(ctx context.Context, fn func(*State) error) error {
	err := b.Backend.Update(ctx, fn)
	if err == nil {
		b.commits++
	}
	return err
}

func BenchmarkCommerceReviewRecovery(b *testing.B) {
	for _, count := range []int{100, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			backend := &benchmarkRecoveryBackend{Backend: benchmarkCommerceBackend(b, count, 50, true)}
			service := &Service{Backend: backend, ReviewShop: func(context.Context, ShopSettlement) error { return nil }}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := service.Recover(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(backend.commits)/float64(b.N), "commits/op")
		})
	}
}
