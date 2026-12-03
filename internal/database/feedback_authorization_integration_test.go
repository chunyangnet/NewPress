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
	"newpress.local/newpress/internal/feedback"
)

func feedbackAuthorityRows(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var value string
	if err := pool.QueryRow(t.Context(), `SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY slug),'[]'::jsonb)::text FROM np_feedback_boards t`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestPostgreSQLFeedbackWriteActorOneConnection(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewFeedbackRepository(pool), currencyAuthorityManager(t, pool)
	owner := feedback.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	for _, operation := range []string{"create", "configure", "submit", "replay"} {
		for _, outcome := range []string{"denied-entry", "denied-commit", "cancel-commit", "downgrade-entry", "downgrade-commit", "allowed"} {
			t.Run(operation+"/"+outcome, func(t *testing.T) {
				slug := operation + "-" + outcome
				settings := feedback.Defaults()
				settings.Moderation = true
				create := feedback.Command{Action: "create", Key: "pg-feedback-create-key", Settings: &settings}
				cmd := create
				if operation != "create" {
					first, err := store.Apply(t.Context(), slug, owner, create, now)
					if err != nil {
						t.Fatal(err)
					}
					cmd = feedback.Command{Action: "submit", Key: "pg-feedback-submit-key", Version: first.Version, Title: "Feedback item", Body: "Feedback body", Kind: "issue"}
					if operation == "configure" {
						settings.Name = "Changed name"
						cmd = feedback.Command{Action: "configure", Key: "pg-feedback-configure-key", Version: first.Version, Settings: &settings}
					}
					if operation == "replay" {
						if _, err := store.Apply(t.Context(), slug, owner, cmd, now); err != nil {
							t.Fatal(err)
						}
					}
				}
				token, _, err := manager.AuthenticateContext(t.Context(), slug, "currency-user-0", "Isolated currency integration password")
				if err != nil {
					t.Fatal(err)
				}
				before := feedbackAuthorityRows(t, pool)
				parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				checks, denied := 0, errors.New("feedback session revoked")
				ctx := feedback.WithWriteActor(parent, func(bound context.Context) (feedback.Actor, error) {
					checks++
					if authorizationQueries(bound, pool) == pool {
						t.Error("session lookup did not reuse held connection")
					}
					if _, err := manager.ResolveSession(bound, token); err != nil {
						return feedback.Actor{}, err
					}
					if checks == 2 && operation != "replay" {
						var stagedVersion int64
						if err := authorizationQueries(bound, pool).QueryRow(bound, `SELECT version FROM np_feedback_boards WHERE slug=$1`, slug).Scan(&stagedVersion); err != nil || stagedVersion != cmd.Version+1 {
							t.Error("final check did not run after staging rows", stagedVersion, err)
						}
					}
					if outcome == "denied-entry" || outcome == "denied-commit" && checks == 2 {
						return feedback.Actor{}, denied
					}
					if outcome == "cancel-commit" && checks == 2 {
						cancel()
					}
					if outcome == "downgrade-entry" || outcome == "downgrade-commit" && checks == 2 {
						return feedback.Actor{ID: owner.ID, Roles: []string{"subscriber"}}, nil
					}
					return owner, nil
				})
				result, err := store.Apply(ctx, slug, owner, cmd, now)
				after := feedbackAuthorityRows(t, pool)
				var want error
				switch outcome {
				case "denied-entry", "denied-commit":
					want = denied
				case "cancel-commit":
					want = context.Canceled
				case "downgrade-entry", "downgrade-commit":
					if operation == "create" || operation == "configure" {
						want = feedback.ErrForbidden
					} else if outcome == "downgrade-commit" && operation == "submit" {
						want = feedback.ErrConflict
					}
				}
				if !errors.Is(err, want) {
					t.Fatal("transaction outcome", result, err, want, checks)
				}
				if want != nil {
					if result != (feedback.Result{}) || before != after {
						t.Fatal("rejected transaction changed board or receipts", result)
					}
				} else {
					if checks != 2 || result.Replay != (operation == "replay") || (operation == "replay") != (before == after) {
						t.Fatal("allowed write/replay", result, checks)
					}
					if operation == "submit" && outcome == "downgrade-entry" {
						b, err := store.Get(t.Context(), slug)
						if err != nil || len(b.Items) != 1 || b.Items[0].Visibility != "pending" {
							t.Fatal("database moderation bypassed", err)
						}
					}
				}
			})
		}
	}
}

func TestPostgreSQLFeedbackWriteActorLockWait(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	application := fmt.Sprintf("feedback-authority-%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewFeedbackRepository(pool), currencyAuthorityManager(t, pool)
	owner := feedback.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	for _, boundary := range []string{"row", "registry"} {
		for _, outcome := range []string{"revoked", "cancel", "allowed"} {
			t.Run(boundary+"/"+outcome, func(t *testing.T) {
				slug := boundary + "-" + outcome
				settings := feedback.Defaults()
				cmd := feedback.Command{Action: "create", Key: "pg-feedback-wait-create", Settings: &settings}
				if boundary == "row" {
					first, err := store.Apply(t.Context(), slug, owner, cmd, now)
					if err != nil {
						t.Fatal(err)
					}
					cmd = feedback.Command{Action: "submit", Key: "pg-feedback-wait-submit", Version: first.Version, Title: "Queued feedback", Body: "Feedback body", Kind: "issue"}
				}
				token, _, err := manager.AuthenticateContext(t.Context(), slug, "currency-user-0", "Isolated currency integration password")
				if err != nil {
					t.Fatal(err)
				}
				before := feedbackAuthorityRows(t, pool)
				blocker, err := base.pool.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer blocker.Rollback(context.Background())
				if boundary == "row" {
					_, err = blocker.Exec(t.Context(), `SELECT slug FROM np_feedback_boards WHERE slug=$1 FOR UPDATE`, slug)
				} else {
					_, err = blocker.Exec(t.Context(), `SELECT pg_advisory_xact_lock(1760034108)`)
				}
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
				defer cancel()
				guarded := feedback.WithWriteActor(ctx, func(bound context.Context) (feedback.Actor, error) {
					if _, err := manager.ResolveSession(bound, token); err != nil {
						return feedback.Actor{}, err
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
				after := feedbackAuthorityRows(t, pool)
				if (outcome != "allowed") != (before == after) {
					t.Fatal("wrong durable state after lock wait")
				}
			})
		}
	}
}
