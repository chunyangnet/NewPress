package database

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/settingswrite"
)

// The existing fixture creates an isolated schema and skips without the test
// DSN. Exercise real rollback and original-session reads with just one connection.
func TestPostgreSQLSettingsWriteAuthorityOneConnection(t *testing.T) {
	base, _, _ := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	manager := currencyAuthorityManager(t, pool)
	for _, area := range []string{"site", "theme"} {
		for _, operation := range []string{"create", "update"} {
			t.Run(area+"/"+operation, func(t *testing.T) {
				key := "settings-" + area + "-" + operation
				var write func(context.Context) (bool, error)
				var read func() ([]byte, bool, error)
				if area == "site" {
					r := newSiteSettingsRepository(pool, key)
					const beforeRevision = "1111111111111111"
					const afterRevision = "2222222222222222"
					if operation == "update" {
						if ok, err := r.Create(t.Context(), beforeRevision, []byte(`{"revision":"1111111111111111"}`)); err != nil || !ok {
							t.Fatal(ok, err)
						}
					}
					write = func(ctx context.Context) (bool, error) {
						if operation == "create" {
							return r.Create(ctx, afterRevision, []byte(`{"revision":"2222222222222222"}`))
						}
						return r.CompareAndSwap(ctx, beforeRevision, afterRevision, []byte(`{"revision":"2222222222222222"}`))
					}
					read = func() ([]byte, bool, error) { return r.Load(t.Context()) }
				} else {
					r := NewThemeSettingsRepository(pool)
					document := func(headline string) []byte {
						return []byte(fmt.Sprintf(`{"theme":%q,"schema":1,"values":{"headline":%q}}`, key, headline))
					}
					if operation == "update" {
						if ok, err := r.Create(t.Context(), key, document("before")); err != nil || !ok {
							t.Fatal(ok, err)
						}
					}
					write = func(ctx context.Context) (bool, error) {
						if operation == "create" {
							return r.Create(ctx, key, document("after"))
						}
						return r.CompareAndSwap(ctx, key, 1, document("after"))
					}
					read = func() ([]byte, bool, error) { p, _, found, err := r.Load(t.Context(), key); return p, found, err }
				}
				before, exists, err := read()
				if err != nil {
					t.Fatal(err)
				}
				token, _, err := manager.AuthenticateContext(t.Context(), key, "currency-user-0", "Isolated currency integration password")
				if err != nil {
					t.Fatal(err)
				}
				denied := errors.New("settings permission revoked")
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				checks := 0
				ctx = settingswrite.WithAccess(ctx, func(bound context.Context) error {
					checks++
					if _, err := manager.ResolveSession(bound, token); err != nil {
						return err
					}
					if authorizationQueries(bound, pool) != pool {
						return denied
					}
					return nil
				})
				ok, err := write(ctx)
				after, found, readErr := read()
				if ok || !errors.Is(err, denied) || readErr != nil || found != exists || !bytes.Equal(before, after) || checks != 2 {
					t.Fatal("denial did not roll back", ok, err, readErr, checks)
				}
				ctx, cancel2 := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel2()
				ctx = settingswrite.WithAccess(ctx, func(bound context.Context) error { _, err := manager.ResolveSession(bound, token); return err })
				if ok, err := write(ctx); err != nil || !ok {
					t.Fatal("authorized retry", ok, err)
				}
			})
		}
	}
}

func TestPostgreSQLSettingsWriteAuthorityAfterRowWait(t *testing.T) {
	base, _, _ := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	application := fmt.Sprintf("settings_authority_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	manager := currencyAuthorityManager(t, pool)
	for _, area := range []string{"site", "theme"} {
		t.Run(area, func(t *testing.T) {
			key := "row-wait-" + area
			var write func(context.Context) (bool, error)
			var read func() ([]byte, error)
			query := ""
			if area == "site" {
				r := newSiteSettingsRepository(pool, key)
				if ok, err := r.Create(t.Context(), "3333333333333333", []byte(`{"revision":"3333333333333333"}`)); err != nil || !ok {
					t.Fatal(ok, err)
				}
				write = func(ctx context.Context) (bool, error) {
					return r.CompareAndSwap(ctx, "3333333333333333", "4444444444444444", []byte(`{"revision":"4444444444444444"}`))
				}
				read = func() ([]byte, error) { p, _, err := r.Load(t.Context()); return p, err }
				query = `SELECT settings_key FROM np_site_settings WHERE settings_key=$1 FOR UPDATE`
			} else {
				r := NewThemeSettingsRepository(pool)
				document := func(headline string) []byte {
					return []byte(fmt.Sprintf(`{"theme":%q,"schema":1,"values":{"headline":%q}}`, key, headline))
				}
				if ok, err := r.Create(t.Context(), key, document("before")); err != nil || !ok {
					t.Fatal(ok, err)
				}
				write = func(ctx context.Context) (bool, error) {
					return r.CompareAndSwap(ctx, key, 1, document("after"))
				}
				read = func() ([]byte, error) { p, _, _, err := r.Load(t.Context(), key); return p, err }
				query = `SELECT theme_slug FROM np_theme_settings WHERE theme_slug=$1 FOR UPDATE`
			}
			before, err := read()
			if err != nil {
				t.Fatal(err)
			}
			token, _, err := manager.AuthenticateContext(t.Context(), key, "currency-user-0", "Isolated currency integration password")
			if err != nil {
				t.Fatal(err)
			}
			holder, err := base.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(context.Background())
			if _, err = holder.Exec(t.Context(), query, key); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ctx = settingswrite.WithAccess(ctx, func(bound context.Context) error { _, err := manager.ResolveSession(bound, token); return err })
			done := make(chan error, 1)
			go func() { _, err := write(ctx); done <- err }()
			deadline, ticker := time.NewTimer(4*time.Second), time.NewTicker(10*time.Millisecond)
			defer deadline.Stop()
			defer ticker.Stop()
			for {
				var blocked bool
				if err := base.pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, application).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					break
				}
				select {
				case err := <-done:
					t.Fatal("did not wait", err)
				case <-deadline.C:
					t.Fatal("row wait not observed")
				case <-ticker.C:
				}
			}
			logout, cancelLogout := context.WithTimeout(t.Context(), time.Second)
			err = currencyAuthorityManager(t, base.pool).RevokeSessionContext(logout, token)
			cancelLogout()
			if err != nil {
				t.Fatal("logout blocked behind settings", err)
			}
			if err := holder.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			select {
			case err = <-done:
			case <-ctx.Done():
				t.Fatal("settings waiter did not return")
			}
			after, readErr := read()
			if !errors.Is(err, auth.ErrSessionNotFound) || readErr != nil || !bytes.Equal(before, after) {
				t.Fatal("revoked waiter committed", err, readErr)
			}
		})
	}
}
