package database

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
)

type registrationCommitTraceKey struct{}

type registrationCommitTrace struct {
	armed          atomic.Bool
	commits        atomic.Int32
	afterQueries   atomic.Int32
	userReads      atomic.Int32
	cancelSnapshot bool
	cancel         context.CancelFunc
}

func (trace *registrationCommitTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if trace.armed.Load() && trace.commits.Load() > 0 {
		trace.afterQueries.Add(1)
	}
	if trace.armed.Load() && strings.Contains(data.SQL, "FROM np_users u WHERE u.id=$1") {
		if trace.userReads.Add(1) == 2 && trace.cancelSnapshot {
			trace.cancel()
		}
	}
	return context.WithValue(ctx, registrationCommitTraceKey{}, strings.ToLower(strings.TrimSpace(data.SQL)) == "commit")
}

func TestPostgreSQLRegistrationBindingProjectionFailureRollsBack(t *testing.T) {
	ctx, base := openSetupIntegrationPool(t)
	if err := Migrate(ctx, base); err != nil {
		t.Fatal(err)
	}
	bound, cancel := context.WithCancel(ctx)
	defer cancel()
	trace := &registrationCommitTrace{cancelSnapshot: true, cancel: cancel}
	cfg := base.Config()
	cfg.MaxConns = 1
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo := NewUserRepository(pool)
	if err = repo.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Projection rollback fixture password 2026")
	if err != nil {
		t.Fatal(err)
	}
	input := auth.UserInput{Username: "projection-failure", DisplayName: "Original", RoleSlugs: []string{"subscriber"}, OAuthProvider: "github", ExternalKey: auth.RegistrationCodeHash("projection-subject")}
	u, err := repo.CreateUser(ctx, auth.UserMutation{}, input, hash)
	if err != nil {
		t.Fatal(err)
	}
	before := registrationCommitRows(t, ctx, base)
	input.DisplayName = "Must roll back"
	trace.armed.Store(true)
	_, err = repo.BindRegistration(bound, u.ID, u.Version, input, "")
	trace.armed.Store(false)
	if trace.userReads.Load() != 2 || !errors.Is(err, context.Canceled) {
		t.Fatal("projection boundary not exercised", trace.userReads.Load(), err)
	}
	if trace.commits.Load() != 0 {
		t.Error("projection failure occurred after durable commit")
	}
	if after := registrationCommitRows(t, ctx, base); !reflect.DeepEqual(before, after) {
		t.Fatal("projection failure left durable user or audit mutation")
	}
}

func (trace *registrationCommitTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	commit, _ := ctx.Value(registrationCommitTraceKey{}).(bool)
	if trace.armed.Load() && commit && data.Err == nil {
		trace.commits.Add(1)
		if trace.cancel != nil && !trace.cancelSnapshot {
			trace.cancel()
		}
	}
}

func TestPostgreSQLRegistrationBindingReturnsCommittedSnapshot(t *testing.T) {
	ctx, base := openSetupIntegrationPool(t)
	if err := Migrate(ctx, base); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"normal", "cancel-after-commit"} {
		t.Run(mode, func(t *testing.T) {
			trace := &registrationCommitTrace{}
			cfg := base.Config()
			cfg.MaxConns = 1
			cfg.ConnConfig.Tracer = trace
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			repo := NewUserRepository(pool)
			if err = repo.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
				t.Fatal(err)
			}
			hash, err := auth.HashPassword("Postcommit binding result fixture 2026")
			if err != nil {
				t.Fatal(err)
			}
			input := auth.UserInput{Username: "result-" + mode, DisplayName: "Before", Email: mode + "@example.test", RoleSlugs: []string{"author"}, OAuthProvider: "github", ExternalKey: auth.RegistrationCodeHash("result-" + mode)}
			before, err := repo.CreateUser(ctx, auth.UserMutation{}, input, hash)
			if err != nil {
				t.Fatal(err)
			}
			input.DisplayName = "Committed"
			input.Phone, input.PhoneVerified = "+14155552671", true
			if mode == "cancel-after-commit" {
				input.Phone = "+14155552672"
			}
			input.RegistrationKey = auth.RegistrationCodeHash("request-" + mode)
			input.RegistrationDigest = auth.RegistrationCodeHash("body-" + mode)
			bound := ctx
			if mode == "cancel-after-commit" {
				var cancel context.CancelFunc
				bound, cancel = context.WithCancel(ctx)
				defer cancel()
				trace.cancel = cancel
			}
			trace.armed.Store(true)
			u, err := repo.BindRegistration(bound, before.ID, before.Version, input, "")
			trace.armed.Store(false)
			if trace.commits.Load() != 1 {
				t.Fatal("fixture did not observe a successful commit", trace.commits.Load(), err)
			}
			if trace.afterQueries.Load() != 0 {
				t.Error("binding reacquired database after durable commit", trace.afterQueries.Load())
			}
			if err != nil {
				t.Error("successful commit reported a later read error", err)
			}
			current, readErr := NewUserRepository(base).GetUser(ctx, before.ID)
			if readErr != nil || current.Version != before.Version+1 || current.DisplayName != "Committed" {
				t.Fatal("binding was not durable", readErr)
			}
			if u.ID != current.ID || u.Version != current.Version || u.RegistrationVersion != current.RegistrationVersion ||
				u.RegistrationDigest != input.RegistrationDigest || u.PhoneVerifiedAt == nil || !u.HasRole("author") || u.DisplayName != current.DisplayName {
				t.Error("returned snapshot did not match committed account fields and original roles")
			}
		})
	}
}
