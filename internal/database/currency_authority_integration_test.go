package database

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/virtualcurrency"
)

func currencyAuthorityManager(t *testing.T, pool *pgxpool.Pool) *auth.Manager {
	t.Helper()
	manager, err := auth.NewWithContext(t.Context(), auth.Config{Users: NewUserRepository(pool), Sessions: NewSessionRepository(pool)})
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

// Run against a real isolated schema when NEWPRESS_TEST_DATABASE_URL is set.
// A second pool acquisition in the callback would exhaust this one-connection
// pool; these assertions cannot be replaced by a mock commit test.
func TestPostgreSQLCurrencyWriteAuthorityOneConnection(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns = 1
	config.MinConns = 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := NewCurrencyRepository(pool)
	manager := currencyAuthorityManager(t, pool)
	cfg, err := store.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cfg.CheckInEnabled, cfg.RequireVerifiedEmail = true, false
	cfg, err = store.UpdateSettings(t.Context(), cfg.Version, cfg)
	if err != nil {
		t.Fatal(err)
	}
	currencyPGSeed(t, store, cfg, ids[0], ids[0], 1000)
	actions := []struct {
		name string
		run  func(context.Context, virtualcurrency.Settings) error
	}{
		{"settings", func(ctx context.Context, c virtualcurrency.Settings) error {
			c.Name = "Authorized PG currency"
			_, e := store.UpdateSettings(ctx, c.Version, c)
			return e
		}},
		{"adjust", func(ctx context.Context, c virtualcurrency.Settings) error {
			_, e := store.Adjust(ctx, virtualcurrency.Adjustment{ActorID: ids[0], UserID: ids[0], Delta: 5, ExpectedVersion: c.Version, RequestID: "pg-authority-adjust", Reason: "authority integration"})
			return e
		}},
		{"transfer", func(ctx context.Context, c virtualcurrency.Settings) error {
			_, e := store.Transfer(ctx, virtualcurrency.TransferInput{UserID: ids[0], RecipientID: ids[1], Amount: 1, ExpectedVersion: c.Version, RequestID: "pg-authority-transfer"})
			return e
		}},
		{"reward", func(ctx context.Context, c virtualcurrency.Settings) error {
			_, e := store.Reward(ctx, virtualcurrency.RewardInput{UserID: ids[0], Kind: virtualcurrency.RewardCheckIn, ExpectedVersion: c.Version, RequestID: "pg-authority-checkin", VerifiedEmail: true})
			return e
		}},
		{"spend", func(ctx context.Context, c virtualcurrency.Settings) error {
			_, _, e := store.Spend(ctx, virtualcurrency.SpendInput{UserID: ids[0], Amount: 1, ExpectedVersion: c.Version, RequestID: "pg-authority-spend", Reason: "authority integration"})
			return e
		}},
		{"cancel-spend", func(ctx context.Context, c virtualcurrency.Settings) error {
			_, _, e := store.CancelSpend(ctx, virtualcurrency.SpendInput{UserID: ids[0], Amount: 1, ExpectedVersion: c.Version, RequestID: "pg-authority-cancel", Reason: "authority integration"})
			return e
		}},
		{"create", func(ctx context.Context, _ virtualcurrency.Settings) error {
			_, _, e := NewCurrencyCatalog(pool).Create(ctx, virtualcurrency.CreateCurrency{ActorID: ids[0], Key: "guarded", Name: "Guarded currency", Symbol: "G", Precision: 2, RequestID: "pg-authority-create"})
			return e
		}},
	}
	snapshot := func() any {
		values := []any{}
		for _, id := range ids[:2] {
			w, e := store.Wallet(t.Context(), id, 0, 100)
			if e != nil {
				t.Fatal(e)
			}
			values = append(values, w)
		}
		items, e := NewCurrencyCatalog(pool).List(t.Context())
		if e != nil {
			t.Fatal(e)
		}
		return append(values, items)
	}
	for _, action := range actions {
		t.Run(action.name, func(t *testing.T) {
			cfg, e := store.Settings(t.Context())
			if e != nil {
				t.Fatal(e)
			}
			token, _, e := manager.AuthenticateContext(t.Context(), action.name, "currency-user-0", "Isolated currency integration password")
			if e != nil {
				t.Fatal(e)
			}
			guard := func(token string) context.Context {
				return virtualcurrency.WithWriteAuthorization(t.Context(), func(ctx context.Context) error { _, e := manager.ResolveSession(ctx, token); return e })
			}
			before := snapshot()
			if e = manager.RevokeSessionContext(t.Context(), token); e != nil {
				t.Fatal(e)
			}
			ctx, stop := context.WithTimeout(guard(token), 8*time.Second)
			e = action.run(ctx, cfg)
			stop()
			if !errors.Is(e, auth.ErrSessionNotFound) || !reflect.DeepEqual(before, snapshot()) {
				t.Fatalf("revoked transaction changed state or failed to resolve: %v", e)
			}
			token, _, e = manager.AuthenticateContext(t.Context(), action.name+"-retry", "currency-user-0", "Isolated currency integration password")
			if e != nil {
				t.Fatal(e)
			}
			ctx, stop = context.WithTimeout(guard(token), 8*time.Second)
			e = action.run(ctx, cfg)
			stop()
			if e != nil || reflect.DeepEqual(before, snapshot()) {
				t.Fatalf("authorized retry failed with one connection: %v", e)
			}
			if action.name != "settings" {
				after := snapshot()
				if e = manager.RevokeSessionContext(t.Context(), token); e != nil {
					t.Fatal(e)
				}
				ctx, stop = context.WithTimeout(guard(token), 8*time.Second)
				e = action.run(ctx, cfg)
				stop()
				if !errors.Is(e, auth.ErrSessionNotFound) || !reflect.DeepEqual(after, snapshot()) {
					t.Fatalf("revoked replay bypassed guard: %v", e)
				}
			}
		})
	}
}

func TestPostgreSQLCurrencyWriteAuthorityAfterRowWait(t *testing.T) {
	base, cfg, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns = 1
	config.MinConns = 0
	application := fmt.Sprintf("currency_authority_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := NewCurrencyRepository(pool)
	manager := currencyAuthorityManager(t, pool)
	revoker := currencyAuthorityManager(t, base.pool)
	token, _, err := manager.AuthenticateContext(t.Context(), "row-wait", "currency-user-0", "Isolated currency integration password")
	if err != nil {
		t.Fatal(err)
	}
	holder, err := base.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(context.Background())
	if _, err = holder.Exec(t.Context(), `SELECT id FROM np_currency_settings WHERE currency_key='main' AND id=1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	ctx = virtualcurrency.WithWriteAuthorization(ctx, func(bound context.Context) error { _, e := manager.ResolveSession(bound, token); return e })
	done := make(chan error, 1)
	go func() {
		_, e := store.Adjust(ctx, virtualcurrency.Adjustment{ActorID: ids[0], UserID: ids[0], Delta: 7, ExpectedVersion: cfg.Version, RequestID: "pg-authority-row-wait", Reason: "row wait authority"})
		done <- e
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		if err = base.pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, application).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err = <-done:
			t.Fatal("mutation did not wait for row lock", err)
		case <-deadline.C:
			t.Fatal("row lock wait was not observed")
		case <-ticker.C:
		}
	}
	if err = revoker.RevokeSessionContext(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if err = holder.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
	case <-ctx.Done():
		t.Fatal("mutation did not return after row unlock")
	}
	if !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatalf("revoked row waiter committed: %v", err)
	}
	if balance, e := store.Balance(t.Context(), ids[0]); e != nil || balance != 0 {
		t.Fatal("revoked waiter changed balance", balance, e)
	}
	if receipt, _, e := store.Receipt(t.Context(), ids[0], "pg-authority-row-wait"); e != nil || len(receipt) != 0 {
		t.Fatal("revoked waiter consumed receipt", e)
	}
}
