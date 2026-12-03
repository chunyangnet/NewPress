package database

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/shop"
)

func TestPostgreSQLShopCouponSingleConnection(t *testing.T) {
	coin, _, users := currencyPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	config := coin.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	application := fmt.Sprintf("shop_coupon_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := &shop.Service{Backend: NewShopBackend(pool), Users: NewUserRepository(pool), Members: NewProgressionStore(pool)}
	settings, err := s.Members.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Levels.Enabled = true
	if _, err = s.Members.UpdateSettings(ctx, settings.Version, settings); err != nil {
		t.Fatal(err)
	}
	c := shop.InitialState().Catalog
	c.Enabled = true
	c.Products = []shop.Product{{Key: "book", Title: "Book", Enabled: true, Kind: "virtual", Mode: "direct", Currency: "CNY", Price: 100, Stock: 5}}
	c, err = s.SaveCatalog(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	coupon := shop.Coupon{Code: "BOOK10", Title: "Book discount", Kind: "fixed", Value: 10, Currency: "CNY", Enabled: true, PerUserLimit: 1, Levels: []string{"beginner"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)}
	if _, err := s.SaveCoupons(ctx, 0, []shop.Coupon{coupon}); err != nil {
		t.Fatal(err)
	}
	for _, user := range users[:2] {
		if _, err = s.ClaimCoupon(ctx, user, coupon.Code); err != nil {
			t.Fatal("claim", err)
		}
	}
	buy := shop.Purchase{QuoteInput: shop.QuoteInput{Product: "book", Quantity: 1, Coupon: coupon.Code}, UserID: users[0], Version: c.Version, RequestID: "book-checkout", Accepted: true}
	order, err := s.Create(ctx, buy)
	if err != nil || order.Total != 90 {
		t.Fatalf("discounted checkout total %d, error %v", order.Total, err)
	}
	rowVersion := func() string {
		t.Helper()
		var version string
		if err := coin.pool.QueryRow(ctx, `SELECT xmin::text FROM np_shop_state WHERE id=1`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}
	beforeReplay := rowVersion()
	again, err := s.Create(ctx, buy)
	if err != nil || again.ID != order.ID {
		t.Fatalf("replay %s: %v", again.ID, err)
	}

	if err := s.Advance(ctx); err != nil {
		t.Fatal(err)
	}
	if rowVersion() != beforeReplay {
		t.Fatal("idle advance or successful replay replaced the shop row")
	}

	// Hold the inventory row until the second buyer is demonstrably waiting,
	// then disable the coupon. The eventual admission must use the new state.
	next, err := s.Backend.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	buy.UserID, buy.Version = users[1], next.Catalog.Version
	blocker, err := coin.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(ctx)
	if _, err = blocker.Exec(ctx, `SELECT id FROM np_shop_state WHERE id=1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := s.Create(ctx, buy); done <- err }()
	waitForShopRowLock(t, ctx, coin.pool, application)
	if _, err = blocker.Exec(ctx, `UPDATE np_shop_state SET data=jsonb_set(data,'{coupons,0,enabled}','false') WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; !errors.Is(err, shop.ErrIneligible) {
		t.Fatalf("checkout following coupon disable: %v", err)
	}
	state, err := s.Backend.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Orders) != 1 || state.Catalog.Products[0].Stock != 4 {
		t.Fatalf("unexpected reservation: orders=%d stock=%d", len(state.Orders), state.Catalog.Products[0].Stock)
	}
	for _, claim := range state.Claims {
		if claim.UserID == users[1] && claim.Status != "available" {
			t.Fatalf("second claim is %s", claim.Status)
		}
	}
	// Both checks must see the committed eligibility change after the row wait.
	coupon.Enabled = true
	if _, err = s.SaveCoupons(ctx, state.CouponVersion, []shop.Coupon{coupon}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"suspend", "level"} {
		blocker, err := coin.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback(ctx)
		if _, err = blocker.Exec(ctx, `SELECT id FROM np_shop_state WHERE id=1 FOR UPDATE`); err != nil {
			t.Fatal(err)
		}
		go func() { _, err := s.Create(ctx, buy); done <- err }()
		waitForShopRowLock(t, ctx, coin.pool, application)
		if change == "suspend" {
			_, err = blocker.Exec(ctx, `UPDATE np_users SET status='suspended' WHERE id=$1`, users[1])
		} else {
			_, err = blocker.Exec(ctx, `UPDATE np_progress_settings SET data=jsonb_set(data,'{levels,enabled}','false') WHERE id=1`)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err = blocker.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err = <-done; !errors.Is(err, shop.ErrIneligible) {
			t.Fatalf("%s after inventory wait: %v", change, err)
		}
		if change == "suspend" {
			if _, err = coin.pool.Exec(ctx, `UPDATE np_users SET status='active' WHERE id=$1`, users[1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	state, err = s.Backend.Read(ctx)
	if err != nil || len(state.Orders) != 1 {
		t.Fatalf("rejected eligibility changed orders: %d, %v", len(state.Orders), err)
	}
}

func waitForShopRowLock(t *testing.T, ctx context.Context, pool *pgxpool.Pool, app string) {
	t.Helper()
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, app).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
