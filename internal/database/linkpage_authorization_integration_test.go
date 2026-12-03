package database

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/linkpage"
)

func linkPageAuthorityRows(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var value string
	if err := pool.QueryRow(t.Context(), `SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY slug),'[]'::jsonb)::text FROM np_link_pages t`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestPostgreSQLLinkPageWriteActorOneConnection(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewLinkPageRepository(pool), currencyAuthorityManager(t, pool)
	owner := linkpage.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	for _, operation := range []string{"create", "configure", "save_item", "delete_item", "replay"} {
		for _, outcome := range []string{"denied-entry", "denied-commit", "cancel-commit", "changed-id", "downgrade-entry", "downgrade-commit", "allowed"} {
			t.Run(operation+"/"+outcome, func(t *testing.T) {
				slug := operation + "-" + outcome
				// Slugs use hyphens, while API action identifiers use underscores.
				if operation == "save_item" {
					slug = "save-" + outcome
				}
				if operation == "delete_item" {
					slug = "delete-" + outcome
				}
				settings := linkpage.Defaults()
				create := linkpage.Command{Action: "create", Key: "pg-link-create-key", ExpectedUserID: owner.ID, Settings: &settings}
				cmd := create
				if operation != "create" {
					first, err := store.Apply(t.Context(), slug, owner, create, now)
					if err != nil {
						t.Fatal(err)
					}
					cmd = linkpage.Command{Action: "save_item", Key: "pg-link-save-key", ExpectedUserID: owner.ID, Version: first.Version, Item: &linkpage.Item{Name: "Example", URL: "https://example.com/", Enabled: true}}
					if operation == "configure" {
						settings.Name = "Changed name"
						cmd = linkpage.Command{Action: operation, Key: "pg-link-configure-key", ExpectedUserID: owner.ID, Version: first.Version, Settings: &settings}
					}
					if operation == "replay" || operation == "delete_item" {
						item, err := store.Apply(t.Context(), slug, owner, cmd, now)
						if err != nil {
							t.Fatal(err)
						}
						if operation == "delete_item" {
							cmd = linkpage.Command{Action: operation, Key: "pg-link-delete-key", ExpectedUserID: owner.ID, Version: item.Version, ItemID: item.ItemID}
						}
					}
				}
				token, _, err := manager.AuthenticateContext(t.Context(), slug, "currency-user-0", "Isolated currency integration password")
				if err != nil {
					t.Fatal(err)
				}
				before := linkPageAuthorityRows(t, pool)
				parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				checks, denied := 0, errors.New("link-page session revoked")
				ctx := linkpage.WithWriteActor(parent, func(bound context.Context) (linkpage.Actor, error) {
					checks++
					if authorizationQueries(bound, pool) == pool {
						t.Error("session lookup did not reuse held connection")
					}
					if _, err := manager.ResolveSession(bound, token); err != nil {
						return linkpage.Actor{}, err
					}
					if checks == 2 && operation != "replay" {
						var staged int64
						if err := authorizationQueries(bound, pool).QueryRow(bound, `SELECT version FROM np_link_pages WHERE slug=$1`, slug).Scan(&staged); err != nil || staged != cmd.Version+1 {
							t.Error("final check did not run after staging rows", staged, err)
						}
					}
					if outcome == "denied-entry" || outcome == "denied-commit" && checks == 2 {
						return linkpage.Actor{}, denied
					}
					if outcome == "cancel-commit" && checks == 2 {
						cancel()
					}
					if outcome == "changed-id" && checks == 2 {
						return linkpage.Actor{ID: ids[1], Admin: true}, nil
					}
					if outcome == "downgrade-entry" || outcome == "downgrade-commit" && checks == 2 {
						return linkpage.Actor{ID: owner.ID}, nil
					}
					return owner, nil
				})
				result, err := store.Apply(ctx, slug, owner, cmd, now)
				after := linkPageAuthorityRows(t, pool)
				var want error
				switch outcome {
				case "denied-entry", "denied-commit":
					want = denied
				case "cancel-commit":
					want = context.Canceled
				case "changed-id", "downgrade-entry", "downgrade-commit":
					want = linkpage.ErrForbidden
				}
				if !errors.Is(err, want) {
					t.Fatal("transaction outcome", result, err, want, checks)
				}
				if want != nil {
					if result != (linkpage.Result{}) || before != after {
						t.Fatal("rejected transaction changed row or receipts", result)
					}
				} else if checks != 2 || result.Replay != (operation == "replay") || (before == after) != (operation == "replay") {
					t.Fatal("allowed write/replay", result, checks)
				}
			})
		}
	}
}

func TestPostgreSQLLinkPageWriteActorLockWait(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	application := fmt.Sprintf("link-page-authority-%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewLinkPageRepository(pool), currencyAuthorityManager(t, pool)
	owner := linkpage.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	for _, boundary := range []string{"row", "registry"} {
		for _, outcome := range []string{"revoked", "cancel", "allowed"} {
			t.Run(boundary+"/"+outcome, func(t *testing.T) {
				slug := boundary + "-" + outcome
				settings := linkpage.Defaults()
				cmd := linkpage.Command{Action: "create", Key: "pg-link-wait-create", ExpectedUserID: owner.ID, Settings: &settings}
				if boundary == "row" {
					first, err := store.Apply(t.Context(), slug, owner, cmd, now)
					if err != nil {
						t.Fatal(err)
					}
					cmd = linkpage.Command{Action: "save_item", Key: "pg-link-wait-save", ExpectedUserID: owner.ID, Version: first.Version, Item: &linkpage.Item{Name: "Queued link", URL: "https://example.com/", Enabled: true}}
				}
				token, _, err := manager.AuthenticateContext(t.Context(), slug, "currency-user-0", "Isolated currency integration password")
				if err != nil {
					t.Fatal(err)
				}
				before := linkPageAuthorityRows(t, pool)
				blocker, err := base.pool.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer blocker.Rollback(context.Background())
				if boundary == "row" {
					_, err = blocker.Exec(t.Context(), `SELECT slug FROM np_link_pages WHERE slug=$1 FOR UPDATE`, slug)
				} else {
					_, err = blocker.Exec(t.Context(), `SELECT pg_advisory_xact_lock(1760034110)`)
				}
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
				defer cancel()
				guarded := linkpage.WithWriteActor(ctx, func(bound context.Context) (linkpage.Actor, error) {
					if _, err := manager.ResolveSession(bound, token); err != nil {
						return linkpage.Actor{}, err
					}
					return owner, nil
				})
				done := make(chan error, 1)
				go func() { _, err := store.Apply(guarded, slug, owner, cmd, now); done <- err }()
				waiting := false
				until := time.Now().Add(3 * time.Second)
				for time.Now().Before(until) {
					if err := base.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock')`, application).Scan(&waiting); err != nil {
						t.Fatal(err)
					}
					if waiting {
						break
					}
					runtime.Gosched()
				}
				if !waiting {
					t.Fatal("request never entered database lock wait")
				}
				if outcome == "revoked" {
					if err := currencyAuthorityManager(t, base.pool).RevokeSessionContext(t.Context(), token); err != nil {
						t.Fatal(err)
					}
				}
				if outcome == "cancel" {
					cancel()
				} else if err := blocker.Rollback(t.Context()); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					var want error
					if outcome == "revoked" {
						want = auth.ErrSessionNotFound
					} else if outcome == "cancel" {
						want = context.Canceled
					}
					if !errors.Is(err, want) {
						t.Fatal("wait outcome", err, want)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("cancelled waiter still requires holder release")
				}
				if outcome == "cancel" {
					if err := blocker.Rollback(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				if (outcome != "allowed") != (before == linkPageAuthorityRows(t, pool)) {
					t.Fatal("wrong durable state after lock wait")
				}
			})
		}
	}
}
