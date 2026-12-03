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

func registrationCommitRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool) []string {
	t.Helper()
	var result []string
	for _, table := range []string{"np_users", "np_oauth_bindings", "np_user_roles", "np_account_access", "np_registration_codes", "np_audit_events"} {
		var rows string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text),'[]'::jsonb)::text FROM `+table+` t`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		result = append(result, table+":"+rows)
	}
	return result
}

func TestPostgreSQLRegistrationCommitAuthorization(t *testing.T) {
	ctx, pool := openSetupIntegrationPool(t)
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	config := pool.Config()
	config.MaxConns = 1
	one, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(one.Close)
	r := NewUserRepository(one)
	if err = r.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Registration commit database fixture 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"create", "bind", "redeem"} {
		t.Run(operation, func(t *testing.T) {
			input := auth.UserInput{Username: "commit-" + operation, DisplayName: "Initial", RoleSlugs: []string{"subscriber"}, OAuthProvider: "github", ExternalKey: auth.RegistrationCodeHash("subject-" + operation)}
			existing, err := r.CreateUser(ctx, auth.UserMutation{}, input, hash)
			if err != nil {
				t.Fatal(err)
			}
			var write func(context.Context) (auth.User, error)
			switch operation {
			case "create":
				write = func(bound context.Context) (auth.User, error) {
					return r.CreateUser(bound, auth.UserMutation{}, auth.UserInput{Username: "commit-created", RoleSlugs: []string{"subscriber"}}, hash)
				}
			case "bind":
				input.DisplayName = "Changed"
				write = func(bound context.Context) (auth.User, error) {
					return r.BindRegistration(bound, existing.ID, existing.Version, input, "")
				}
			case "redeem":
				now := time.Now()
				_, token, err := auth.NewAccessToken(auth.AccessInvite, "commit-redeem@example.test", now)
				if err != nil {
					t.Fatal(err)
				}
				if err = r.IssueAccess(ctx, token, "test"); err != nil {
					t.Fatal(err)
				}
				write = func(bound context.Context) (auth.User, error) {
					return r.RedeemAccess(bound, token.Hash, token.Kind, auth.UserInput{Username: "commit-redeemed"}, hash, now)
				}
			}
			before := registrationCommitRows(t, ctx, pool)
			denied := errors.New("synthetic policy revoked at commit")
			calls := 0
			check := func(bound context.Context) error {
				calls++
				if _, err := r.GetUser(bound, existing.ID); err != nil {
					return err
				}
				return denied
			}
			limited, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if _, err = write(auth.WithWriteAuthorization(limited, check)); !errors.Is(err, denied) || calls != 1 {
				t.Fatalf("write bypassed transaction-bound authorization: calls=%d err=%v", calls, err)
			}
			if after := registrationCommitRows(t, ctx, pool); !reflect.DeepEqual(before, after) {
				t.Fatal("rejected write changed durable user, identity, token, roles, codes or audit")
			}
			calls = 0
			allowed := auth.WithWriteAuthorization(limited, func(bound context.Context) error {
				calls++
				_, err := r.GetUser(bound, existing.ID)
				return err
			})
			if _, err = write(allowed); err != nil || calls != 1 {
				t.Fatal("retry with current authorization failed", calls, err)
			}
		})
	}
}
