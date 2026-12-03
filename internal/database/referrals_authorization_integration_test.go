package database

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
)

func TestPostgreSQLReferralAuthorizationBoundaries(t *testing.T) {
	base := isolatedSessionPool(t)
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 0
	application := fmt.Sprintf("referral_authority_%d", time.Now().UnixNano())
	cfg.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	repo := NewUserRepository(pool)
	const password = "PostgreSQL referral authority password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	for _, boundary := range []string{"allowed", "commit-denied", "row-revoked"} {
		for _, operation := range []string{"generate", "disable", "enable"} {
			t.Run(boundary+"/"+operation, func(t *testing.T) {
				owner, err := repo.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: boundary + "-" + operation, RoleSlugs: []string{"subscriber"}}, hash)
				if err != nil {
					t.Fatal(err)
				}
				m, err := auth.NewWithContext(t.Context(), auth.Config{Users: repo, Sessions: NewSessionRepository(pool)})
				if err != nil {
					t.Fatal(err)
				}
				token, _, err := m.AuthenticateContext(t.Context(), "row-test", owner.Username, password)
				if err != nil {
					t.Fatal(err)
				}
				policy := auth.DefaultReferralPolicy()
				policy.Enabled = true
				if operation != "generate" {
					d, err := repo.GenerateReferral(t.Context(), owner.ID, policy, time.Now().UTC())
					if err != nil {
						t.Fatal(err)
					}
					if operation == "enable" {
						if err := repo.SetReferralCode(t.Context(), owner.ID, d.Codes[0].ID, false); err != nil {
							t.Fatal(err)
						}
					}
				}
				before, err := repo.GetUser(t.Context(), owner.ID)
				if err != nil {
					t.Fatal(err)
				}
				var auditBefore int
				if err := base.QueryRow(t.Context(), `SELECT count(*) FROM np_audit_events WHERE object_id=$1`, strconv.FormatInt(owner.ID, 10)).Scan(&auditBefore); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
				defer cancel()
				checks := 0
				ctx = auth.WithWriteAuthorization(ctx, func(bound context.Context) error {
					checks++
					if _, err := m.ResolveSession(bound, token); err != nil {
						return err
					}
					if boundary == "commit-denied" && checks > 1 {
						return auth.ErrSessionForbidden
					}
					return nil
				})
				run := func() error {
					if operation == "generate" {
						_, err := repo.GenerateReferral(ctx, owner.ID, policy, time.Now().UTC())
						return err
					}
					return repo.SetReferralCode(ctx, owner.ID, before.Referral.Codes[0].ID, operation == "enable")
				}
				var result error
				if boundary == "row-revoked" {
					holder, err := base.Begin(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					defer holder.Rollback(context.Background())
					if _, err := holder.Exec(t.Context(), `SELECT id FROM np_users WHERE id=$1 FOR UPDATE`, owner.ID); err != nil {
						t.Fatal(err)
					}
					done := make(chan error, 1)
					go func() { done <- run() }()
					deadline := time.NewTimer(5 * time.Second)
					defer deadline.Stop()
					tick := time.NewTicker(10 * time.Millisecond)
					defer tick.Stop()
					for {
						var blocked bool
						if err := base.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, application).Scan(&blocked); err != nil {
							t.Fatal(err)
						}
						if blocked {
							break
						}
						select {
						case err := <-done:
							t.Fatal("mutation did not wait for row", err)
						case <-deadline.C:
							t.Fatal("row wait was not observed")
						case <-tick.C:
						}
					}
					revoker, err := auth.NewWithContext(t.Context(), auth.Config{Users: NewUserRepository(base), Sessions: NewSessionRepository(base)})
					if err != nil {
						t.Fatal(err)
					}
					if err := revoker.RevokeSessionContext(t.Context(), token); err != nil {
						t.Fatal(err)
					}
					if err := holder.Rollback(t.Context()); err != nil {
						t.Fatal(err)
					}
					select {
					case result = <-done:
					case <-ctx.Done():
						t.Fatal("row waiter did not finish", ctx.Err())
					}
				} else {
					result = run()
				}
				current, err := repo.GetUser(t.Context(), owner.ID)
				if err != nil {
					t.Fatal(err)
				}
				var auditAfter int
				if err := base.QueryRow(t.Context(), `SELECT count(*) FROM np_audit_events WHERE object_id=$1`, strconv.FormatInt(owner.ID, 10)).Scan(&auditAfter); err != nil {
					t.Fatal(err)
				}
				if boundary == "allowed" {
					if result != nil || reflect.DeepEqual(before.Referral, current.Referral) || auditAfter != auditBefore+1 {
						t.Fatal("authorized one-connection referral write failed", result)
					}
				} else {
					want := auth.ErrSessionForbidden
					if boundary == "row-revoked" {
						want = auth.ErrSessionNotFound
					}
					if !errors.Is(result, want) {
						t.Errorf("revoked SQL write returned %v", result)
					}
					if !reflect.DeepEqual(before, current) || auditBefore != auditAfter {
						t.Error("denied SQL mutation changed users or audit")
					}
				}
				if checks == 0 {
					t.Error("SQL mutation ignored its authorization callback")
				}
			})
		}
	}
}
