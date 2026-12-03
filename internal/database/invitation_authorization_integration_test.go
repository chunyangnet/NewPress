package database

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
)

func TestPostgreSQLInvitationAuthorizationAfterWaits(t *testing.T) {
	base := isolatedSessionPool(t)
	setup := NewUserRepository(base)
	if err := setup.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	const password = "PostgreSQL invitation authority password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	revoker, err := auth.NewWithContext(t.Context(), auth.Config{Users: setup, Sessions: NewSessionRepository(base)})
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"issue", "revoke", "revoke-closed"} {
		for _, boundary := range []string{"pool", "registry-or-row", "audit", "prepared"} {
			if operation == "revoke-closed" && (boundary == "audit" || boundary == "prepared") {
				continue
			}
			for _, outcome := range []string{"revoked", "allowed"} {
				t.Run(operation+"/"+boundary+"/"+outcome, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					name := "invitation-" + operation + "-" + boundary + "-" + outcome
					trace := &accessExpiryTrace{acquireStarted: make(chan struct{}, 1)}
					config := base.Config()
					config.MaxConns, config.MinConns = 1, 0
					config.ConnConfig.RuntimeParams["application_name"] = name
					config.ConnConfig.Tracer = trace
					pool, err := pgxpool.NewWithConfig(ctx, config)
					if err != nil {
						t.Fatal(err)
					}
					defer pool.Close()
					r := NewUserRepository(pool)
					user, err := r.CreateUser(ctx, auth.UserMutation{}, auth.UserInput{Username: name, RoleSlugs: []string{"administrator"}}, hash)
					if err != nil {
						t.Fatal(err)
					}
					m, err := auth.NewWithContext(ctx, auth.Config{Users: r, Sessions: NewSessionRepository(pool)})
					if err != nil {
						t.Fatal(err)
					}
					token, _, err := m.AuthenticateContext(ctx, name, user.Username, password)
					if err != nil {
						t.Fatal(err)
					}
					now := time.Now().UTC().Truncate(time.Second)
					_, invitation, err := auth.NewAccessToken(auth.AccessInvite, name+"@example.test", now)
					if err != nil {
						t.Fatal(err)
					}
					if operation != "issue" {
						if err := r.IssueAccess(ctx, invitation, "fixture"); err != nil {
							t.Fatal(err)
						}
						if operation == "revoke-closed" {
							if err := r.RevokeInvitation(ctx, invitation.Hash, "fixture", now); err != nil {
								t.Fatal(err)
							}
						}
					}
					before := registrationCommitRows(t, ctx, base)
					checks := 0
					bound := auth.WithWriteAuthorization(ctx, func(bound context.Context) error {
						checks++
						p, err := m.ResolveSession(bound, token)
						if err != nil {
							return err
						}
						if !p.Can(auth.CapabilityUsersManage) {
							return auth.ErrSessionForbidden
						}
						if outcome == "revoked" && boundary == "prepared" && checks > 1 {
							return auth.ErrSessionForbidden
						}
						return nil
					})
					var release func()
					if boundary == "pool" {
						holder, err := pool.Acquire(ctx)
						if err != nil {
							t.Fatal(err)
						}
						release = holder.Release
					} else if boundary != "prepared" {
						holder, err := base.Begin(ctx)
						if err != nil {
							t.Fatal(err)
						}
						defer holder.Rollback(context.Background())
						if boundary == "audit" {
							_, err = holder.Exec(ctx, `LOCK TABLE np_audit_events IN SHARE MODE`)
						} else if operation == "issue" {
							_, err = holder.Exec(ctx, `SELECT pg_advisory_xact_lock(914014)`)
						} else {
							_, err = holder.Exec(ctx, `SELECT token_hash FROM np_account_access WHERE token_hash=$1 FOR UPDATE`, invitation.Hash)
						}
						if err != nil {
							t.Fatal(err)
						}
						release = func() {
							if err := holder.Rollback(ctx); err != nil {
								t.Error(err)
							}
						}
					}
					held := release != nil
					defer func() {
						if held {
							release()
						}
					}()
					trace.armed.Store(true)
					done := make(chan error, 1)
					go func() {
						if operation == "issue" {
							done <- r.IssueAccess(bound, invitation, "authority")
						} else {
							done <- r.RevokeInvitation(bound, invitation.Hash, "authority", now)
						}
					}()
					if held {
						if boundary == "pool" {
							select {
							case <-trace.acquireStarted:
							case <-ctx.Done():
								t.Fatal(ctx.Err())
							}
						} else {
							for {
								var blocked bool
								if err := base.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, name).Scan(&blocked); err != nil {
									t.Fatal(err)
								}
								if blocked {
									break
								}
								select {
								case err := <-done:
									t.Fatal("operation did not wait", err)
								case <-ctx.Done():
									t.Fatal(ctx.Err())
								case <-time.After(time.Millisecond):
								}
							}
						}
						if outcome == "revoked" {
							if err := revoker.RevokeSessionContext(ctx, token); err != nil {
								t.Fatal(err)
							}
						}
						release()
						held = false
					}
					select {
					case err = <-done:
					case <-ctx.Done():
						t.Fatal("single-connection authorization deadlocked", ctx.Err())
					}
					trace.armed.Store(false)
					if outcome == "revoked" {
						want := auth.ErrSessionNotFound
						if boundary == "prepared" {
							want = auth.ErrSessionForbidden
						}
						if !errors.Is(err, want) {
							t.Errorf("revoked waiter returned %v; want %v", err, want)
						}
						if after := registrationCommitRows(t, ctx, base); !reflect.DeepEqual(before, after) {
							t.Error("rejected invitation changed account/token/audit tables")
						}
					} else {
						if err != nil {
							t.Fatal("authorized waiter rejected", err)
						}
						var consumed bool
						if err := base.QueryRow(ctx, `SELECT consumed_at IS NOT NULL FROM np_account_access WHERE token_hash=$1`, invitation.Hash).Scan(&consumed); err != nil {
							t.Fatal(err)
						}
						if consumed != (operation != "issue") {
							t.Error("authorized write did not have intended effect")
						}
					}
				})
			}
		}
	}
}
