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

func TestPostgreSQLRegistrationInventoryAuthorizationAfterWaits(t *testing.T) {
	base := isolatedSessionPool(t)
	setup := NewUserRepository(base)
	if err := setup.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	const password = "PostgreSQL inventory authority password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	revoker, err := auth.NewWithContext(t.Context(), auth.Config{Users: setup, Sessions: NewSessionRepository(base)})
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"create", "generate", "update", "delete"} {
		for _, boundary := range []string{"pool", "registry", "audit", "prepared"} {
			for _, outcome := range []string{"revoked", "allowed"} {
				t.Run(operation+"/"+boundary+"/"+outcome, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					name := "inventory-" + operation + "-" + boundary + "-" + outcome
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
					seed, err := r.MutateRegistrationCodes(ctx, auth.RegistrationCodeMutation{Action: "create", Codes: []string{name + "-seed"}, Rules: auth.RegistrationCodeRules{Enabled: true, MaxUses: 3}}, "fixture", now)
					if err != nil {
						t.Fatal(err)
					}
					input := auth.RegistrationCodeMutation{Action: operation, Rules: auth.RegistrationCodeRules{Enabled: true, MaxUses: 3}}
					switch operation {
					case "create":
						input.Codes = []string{name + "-added"}
					case "generate":
						input.Generator = auth.RegistrationCodeGenerator{Count: 2, Prefix: "NEW-", Length: 12, Charset: "friendly", Group: 4}
					case "update", "delete":
						input.Targets = []auth.RegistrationCodeTarget{{ID: seed[0].ID, Version: seed[0].Version}}
						if operation == "update" {
							note := "updated inventory"
							input.Patch.Note = &note
						}
					}
					before := registrationCommitRows(t, ctx, base)
					var originalCount int
					if err := base.QueryRow(ctx, `SELECT count(*) FROM np_registration_codes`).Scan(&originalCount); err != nil {
						t.Fatal(err)
					}
					checks := 0
					bound := auth.WithWriteAuthorization(ctx, func(bound context.Context) error {
						checks++
						p, err := m.ResolveSession(bound, token)
						if err != nil {
							return err
						}
						if !p.Can(auth.CapabilitySettingsManage) {
							return auth.ErrSessionForbidden
						}
						if boundary == "prepared" && outcome == "revoked" && checks > 1 {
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
						if boundary == "registry" {
							_, err = holder.Exec(ctx, `SELECT pg_advisory_xact_lock(914037)`)
						} else {
							_, err = holder.Exec(ctx, `LOCK TABLE np_audit_events IN SHARE MODE`)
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
					go func() { _, err := r.MutateRegistrationCodes(bound, input, "authority", now); done <- err }()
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
									t.Fatal("inventory did not wait", err)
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
						t.Fatal("single-connection inventory check deadlocked", ctx.Err())
					}
					trace.armed.Store(false)
					if outcome == "revoked" {
						want := auth.ErrSessionNotFound
						if boundary == "prepared" {
							want = auth.ErrSessionForbidden
						}
						if !errors.Is(err, want) {
							t.Error("revoked inventory mutation accepted", err)
						}
						if after := registrationCommitRows(t, ctx, base); !reflect.DeepEqual(before, after) {
							t.Error("rejected inventory mutation changed tables or audit")
						}
					} else {
						if err != nil {
							t.Fatal("authorized inventory mutation failed", err)
						}
						want := originalCount
						if operation == "create" {
							want++
						} else if operation == "generate" {
							want += 2
						} else if operation == "delete" {
							want--
						}
						var actual int
						if err := base.QueryRow(ctx, `SELECT count(*) FROM np_registration_codes`).Scan(&actual); err != nil {
							t.Fatal(err)
						}
						if actual != want {
							t.Error("authorized inventory count", actual, want)
						}
						if operation == "update" {
							var note string
							if err := base.QueryRow(ctx, `SELECT note FROM np_registration_codes WHERE id=$1`, seed[0].ID).Scan(&note); err != nil || note != "updated inventory" {
								t.Error("update lost", err)
							}
						}
					}
				})
			}
		}
	}
}
