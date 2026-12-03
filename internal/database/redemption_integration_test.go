package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/commerce"
	"newpress.local/newpress/internal/recognition"
	"newpress.local/newpress/internal/shop"
	"newpress.local/newpress/internal/virtualcurrency"
)

func TestRedemptionBadgePostgresAuthorizationOneConnection(t *testing.T) {
	coin, _, users := currencyPostgres(t)
	config := coin.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 1
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, badge := range []struct{ kind, key string }{{"title", "contributor"}, {"medal", "original"}} {
		t.Run(badge.kind, func(t *testing.T) {
			backend := NewRecognitionBackend(pool)
			s := &recognition.Service{Backend: backend}
			request := "redeem-authorization-" + badge.kind
			receipt := recognition.BadgeReceipt{UserID: users[1], ActorID: users[0], Kind: badge.kind, Key: badge.key}
			denied := errors.New("redemption actor revoked")
			allowed, checked := false, false
			guarded := virtualcurrency.WithWriteAuthorization(ctx, func(bound context.Context) error {
				checked = true
				// A live user lookup must reuse the only connection held by the write.
				if _, err := NewUserRepository(pool).GetUser(bound, receipt.UserID); err != nil {
					return err
				}
				if !allowed {
					return denied
				}
				return nil
			})
			if err := s.RedeemBadge(guarded, request, receipt); !errors.Is(err, denied) || !checked {
				t.Errorf("revoked badge write: checked=%v error=%v", checked, err)
			}
			state, err := backend.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := state.Redemptions[request]; ok {
				t.Error("denied receipt was committed")
			}
			for _, grant := range state.Identity(receipt.UserID).Grants {
				if grant.Key == badge.key {
					t.Error("denied badge was committed")
				}
			}
			allowed = true
			for range 2 {
				if err := s.RedeemBadge(guarded, request, receipt); err != nil {
					t.Fatal(err)
				}
			}
			state, err = backend.Read(ctx)
			if err != nil || state.Redemptions[request] != receipt {
				t.Fatal("missing authorized receipt", err)
			}
			grants, events := 0, 0
			for _, grant := range state.Identity(receipt.UserID).Grants {
				if grant.Key == badge.key {
					grants++
				}
			}
			for _, event := range state.Identity(receipt.UserID).History {
				if event.Key == badge.key {
					events++
				}
			}
			if grants != 1 || events != 1 {
				t.Fatalf("duplicate retry: grants=%d events=%d", grants, events)
			}
		})
	}
}

func TestRedemptionPostgresUsesOneConnection(t *testing.T) {
	coin, _, users := currencyPostgres(t)
	config := coin.pool.Config().Copy()
	config.MaxConns = 1
	config.MinConns = 1
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx = virtualcurrency.WithWriteAuthorization(ctx, func(bound context.Context) error {
		_, err := NewUserRepository(pool).GetUser(bound, users[1])
		return err
	})
	s := &commerce.Service{Backend: NewCommerceBackend(pool), Currencies: NewCurrencyCatalog(pool), Users: NewUserRepository(pool), Members: NewProgressionStore(pool), Recognition: &recognition.Service{Backend: NewRecognitionBackend(pool)}, Shop: &shop.Service{Backend: NewShopBackend(pool), Users: NewUserRepository(pool), Members: NewProgressionStore(pool)}}
	cfg, err := s.Members.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Experience.Enabled = true
	cfg.Levels.Enabled = true
	cfg.Membership.Enabled = true
	if _, err = s.Members.UpdateSettings(ctx, cfg.Version, cfg); err != nil {
		t.Fatal(err)
	}
	if err = s.Shop.Backend.Update(ctx, func(st *shop.State) error {
		st.Catalog.Enabled = true
		st.Coupons = []shop.Coupon{{Code: "BOOK", Title: "书券", Kind: "fixed", Value: 10, Currency: "CNY", PerUserLimit: 1, Memberships: []string{"member"}, StartsAt: time.Now().Add(-time.Hour), EndsAt: time.Now().Add(time.Hour), Enabled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ kind, key, amount string }{{"currency", "main", "12.50"}, {"experience", "", "40"}, {"membership", "member", "2"}, {"title", "contributor", "1"}, {"medal", "original", "1"}, {"coupon", "BOOK", "1"}} {
		codes, err := s.IssueCodes(ctx, users[0], commerce.IssueCodesInput{Title: "读者礼", Kind: item.kind, Key: item.key, Amount: item.amount, Count: 1, Limit: 1, RequestID: commerce.NewID()})
		if err != nil {
			t.Fatal(item, err)
		}
		_, replay, err := s.RedeemCode(ctx, users[1], codes[0])
		if err != nil || replay {
			t.Fatal(item, replay, err)
		}
		_, replay, err = s.RedeemCode(ctx, users[1], codes[0])
		if err != nil || !replay {
			t.Fatal(item, replay, err)
		}
	}
	history, err := s.RedemptionHistory(ctx, users[1])
	if err != nil || len(history) != 6 {
		t.Fatal(len(history), err)
	}
	bal, err := coin.Balance(ctx, users[1])
	if err != nil || bal != 1250 {
		t.Fatal(bal, err)
	}
	codes, err := s.IssueCodes(ctx, users[0], commerce.IssueCodesInput{Title: "恢复领取", Kind: "currency", Key: "main", Amount: "0.25", Count: 1, Limit: 1, RequestID: commerce.NewID()})
	if err != nil {
		t.Fatal(err)
	}
	catalog := s.Currencies
	s.Currencies = nil
	_, _, err = s.RedeemCode(ctx, users[1], codes[0])
	s.Currencies = catalog
	if !errors.Is(err, commerce.ErrUnavailable) {
		t.Fatal("expected pending claim", err)
	}
	history, err = s.RedemptionHistory(ctx, users[1])
	if err != nil || len(history) != 7 || !history[0].Pending {
		t.Fatal(history, err)
	}
	for _, replay := range []bool{false, true} {
		receipt, replayed, err := s.RetryRedemption(ctx, users[1], history[0].ID)
		if err != nil || receipt.Pending || replayed != replay {
			t.Fatal(receipt, replayed, err)
		}
	}
	if bal, err = coin.Balance(ctx, users[1]); err != nil || bal != 1275 {
		t.Fatal(bal, err)
	}
}
