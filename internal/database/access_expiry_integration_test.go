package database

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
)

type accessExpiryTrace struct {
	armed          atomic.Bool
	acquireStarted chan struct{}
}

func (s *accessExpiryTrace) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	if s.armed.Load() {
		select {
		case s.acquireStarted <- struct{}{}:
		default:
		}
	}
	return ctx
}
func (*accessExpiryTrace) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {
}
func (*accessExpiryTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (*accessExpiryTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgreSQLAccessExpiryAfterWaits(t *testing.T) {
	ctx, base := openSetupIntegrationPool(t)
	if err := Migrate(ctx, base); err != nil {
		t.Fatal(err)
	}
	setup := NewUserRepository(base)
	if err := setup.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("PostgreSQL access expiry fixture 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{auth.AccessRegister, auth.AccessInvite, auth.AccessRecover} {
		for _, boundary := range []string{"lookup-pool", "lookup-user-table", "redeem-pool", "redeem-token-row", "redeem-user-row", "redeem-authorization"} {
			if (boundary == "redeem-user-row" || boundary == "lookup-user-table") && kind != auth.AccessRecover {
				continue
			}
			for _, outcome := range []string{"expired", "valid"} {
				t.Run(kind+"/"+boundary+"/"+outcome, func(t *testing.T) {
					name := "expiry-" + kind + "-" + boundary + "-" + outcome
					trace := &accessExpiryTrace{acquireStarted: make(chan struct{}, 1)}
					config := base.Config()
					config.MaxConns = 1
					config.ConnConfig.RuntimeParams["application_name"] = name
					config.ConnConfig.Tracer = trace
					pool, err := pgxpool.NewWithConfig(ctx, config)
					if err != nil {
						t.Fatal(err)
					}
					defer pool.Close()
					r := NewUserRepository(pool)
					owner, err := r.CreateUser(ctx, auth.UserMutation{}, auth.UserInput{Username: "owner-" + name, Email: "owner-" + name + "@example.test", RoleSlugs: []string{"subscriber"}}, hash)
					if err != nil {
						t.Fatal(err)
					}
					email := name + "@example.test"
					if kind == auth.AccessRecover {
						email = owner.Email
					}
					_, token, err := auth.NewAccessToken(kind, email, time.Now())
					if err != nil {
						t.Fatal(err)
					}
					if kind == auth.AccessRecover {
						token.UserID, token.UserVersion = owner.ID, owner.Version
					}
					if err = r.IssueAccess(ctx, token, "fixture"); err != nil {
						t.Fatal(err)
					}
					before := registrationCommitRows(t, ctx, base)
					limited, cancel := context.WithTimeout(ctx, 10*time.Second)
					defer cancel()
					checks := 0
					limited = auth.WithWriteAuthorization(limited, func(bound context.Context) error {
						checks++
						if _, err := r.GetUser(bound, owner.ID); err != nil {
							return err
						}
						if boundary == "redeem-authorization" {
							time.Sleep(120 * time.Millisecond)
						}
						return nil
					})
					remaining := 80 * time.Millisecond
					if outcome == "valid" {
						remaining = time.Minute
					}
					observed := token.ExpiresAt.Add(-remaining)
					var release func()
					if boundary == "lookup-pool" || boundary == "redeem-pool" {
						holder, err := pool.Acquire(ctx)
						if err != nil {
							t.Fatal(err)
						}
						release = holder.Release
					} else if boundary == "redeem-token-row" || boundary == "redeem-user-row" || boundary == "lookup-user-table" {
						holder, err := base.Begin(ctx)
						if err != nil {
							t.Fatal(err)
						}
						defer holder.Rollback(context.Background())
						if boundary == "redeem-token-row" {
							_, err = holder.Exec(ctx, `SELECT token_hash FROM np_account_access WHERE token_hash=$1 FOR UPDATE`, token.Hash)
						} else if boundary == "lookup-user-table" {
							_, err = holder.Exec(ctx, `LOCK TABLE np_users IN ACCESS EXCLUSIVE MODE`)
						} else {
							_, err = holder.Exec(ctx, `SELECT id FROM np_users WHERE id=$1 FOR UPDATE`, owner.ID)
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
						if boundary == "lookup-pool" || boundary == "lookup-user-table" {
							_, err := r.LookupAccess(limited, token.Hash, kind, observed)
							done <- err
							return
						}
						_, err := r.RedeemAccess(limited, token.Hash, kind, auth.UserInput{Username: "new-" + name}, hash, observed)
						done <- err
					}()
					if held {
						if boundary == "lookup-pool" || boundary == "redeem-pool" {
							select {
							case <-trace.acquireStarted:
							case <-limited.Done():
								t.Fatal("pool acquisition never started", limited.Err())
							}
						} else {
							for {
								var blocked bool
								if err := base.QueryRow(limited, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, name).Scan(&blocked); err != nil {
									t.Fatal(err)
								}
								if blocked {
									break
								}
								select {
								case err := <-done:
									t.Fatal("operation did not wait for row", err)
								case <-limited.Done():
									t.Fatal(limited.Err())
								case <-time.After(time.Millisecond):
								}
							}
						}
						time.Sleep(120 * time.Millisecond)
						release()
						held = false
					}
					select {
					case err = <-done:
					case <-limited.Done():
						t.Fatal("waiter or transaction-bound read did not complete", limited.Err())
					}
					trace.armed.Store(false)
					if outcome == "expired" {
						if !errors.Is(err, auth.ErrAccessInvalid) {
							t.Error("expired database waiter accepted", err)
						}
						if after := registrationCommitRows(t, ctx, base); !reflect.DeepEqual(before, after) {
							t.Error("expired database waiter changed users, identities, tokens, roles, codes or audit")
						}
					} else if err != nil {
						t.Fatal("valid database waiter rejected", err)
					}
					if boundary == "redeem-authorization" && checks == 0 {
						t.Error("existing transaction-bound authorization lost")
					}
				})
			}
		}
	}
}
