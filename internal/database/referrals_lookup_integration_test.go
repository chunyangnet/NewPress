package database

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/migrations"
)

type referralLookupQuery struct {
	sql  string
	args []any
	rows int64
}
type referralLookupTrace struct{ queries []referralLookupQuery }
type referralLookupTraceKey struct{}

func (c *referralLookupTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, referralLookupTraceKey{}, referralLookupQuery{sql: data.SQL, args: data.Args})
}
func (c *referralLookupTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	q := ctx.Value(referralLookupTraceKey{}).(referralLookupQuery)
	q.rows = data.CommandTag.RowsAffected()
	c.queries = append(c.queries, q)
}

func TestPostgreSQLReferralLookupProjection(t *testing.T) {
	base := isolatedSessionPool(t)
	ctx := t.Context()
	hash, err := auth.HashPassword("Referral lookup SQL password 2026")
	if err != nil {
		t.Fatal(err)
	}
	_, err = base.Exec(ctx, `INSERT INTO np_users(username,email,password_hash,display_name,status,locale,version,created_at,updated_at,password_changed_at,referral)
		SELECT 'lookup-owner-'||g,'',$1,'Lookup owner','active','zh-CN',1,now(),now(),now(),
		jsonb_build_object('codes',jsonb_build_array(jsonb_build_object('id',lpad(g::text,43,'0'),'code','I-'||lpad(g::text,43,'0'),
		'enabled',true,'max_uses',1000000,'version',1,'created_at',now(),'updated_at',now()))) FROM generate_series(1,2000) g`, hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := base.Exec(ctx, `ANALYZE np_users`); err != nil {
		t.Fatal(err)
	}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 0
	trace := &referralLookupTrace{}
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	r := NewUserRepository(pool)
	if err := r.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	policy := auth.DefaultReferralPolicy()
	policy.Enabled = true
	trace.queries = nil
	child, err := r.CreateUser(ctx, auth.UserMutation{}, auth.UserInput{Username: "lookup-child", RoleSlugs: []string{"subscriber"},
		ReferralHash: auth.RegistrationCodeHash(fmt.Sprintf("I-%043d", 2000)), ReferralPolicy: policy}, hash)
	if err != nil || child.Referral.InviterID == 0 {
		t.Fatal("indexed code cannot register", err)
	}
	var lookup *referralLookupQuery
	for _, q := range trace.queries {
		if strings.HasPrefix(strings.TrimSpace(q.sql), "SELECT") && strings.Contains(q.sql, "FROM np_users") {
			if lookup == nil {
				copy := q
				lookup = &copy
			}
			if q.rows > 2 {
				t.Errorf("one invitation read %d unrelated user rows", q.rows)
			}
		}
	}
	if lookup == nil {
		t.Fatal("owner discovery was not observed")
	}
	if strings.Contains(lookup.sql, "password_hash") {
		t.Error("owner discovery hydrates private user records")
	}
	var plan json.RawMessage
	if err := base.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+lookup.sql, lookup.args...).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	t.Logf("owner lookup plan: %s", plan)
	if !strings.Contains(string(plan), "np_users_referral_codes_idx") {
		t.Error("owner discovery does not use the code lookup index")
	}
	owner, err := r.GetUser(ctx, child.Referral.InviterID)
	if err != nil || owner.Username != "lookup-owner-2000" || owner.Referral.Codes[0].Used != 1 {
		t.Fatal("wrong owner or usage", err)
	}
}

func TestPostgreSQLReferralAmbiguousCodeRejected(t *testing.T) {
	pool := isolatedSessionPool(t)
	r := NewUserRepository(pool)
	if err := r.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Referral ambiguity SQL password 2026")
	if err != nil {
		t.Fatal(err)
	}
	p := auth.DefaultReferralPolicy()
	p.Enabled = true
	first, err := r.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "first-owner", RoleSlugs: []string{"subscriber"}}, hash)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "second-owner", RoleSlugs: []string{"subscriber"}}, hash)
	if err != nil {
		t.Fatal(err)
	}
	d, err := r.GenerateReferral(t.Context(), first.ID, p, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE np_users SET referral=(SELECT referral FROM np_users WHERE id=$1) WHERE id=$2`, first.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	_, err = r.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "ambiguous-child", RoleSlugs: []string{"subscriber"}, ReferralHash: auth.RegistrationCodeHash(d.Codes[0].Code), ReferralPolicy: p}, hash)
	var validation *auth.UserValidationError
	if !errors.As(err, &validation) || validation.Fields["invitation_code"] == "" {
		t.Fatal("ambiguous SQL code selected an owner", err)
	}
	for _, id := range []int64{first.ID, second.ID} {
		u, err := r.GetUser(t.Context(), id)
		if err != nil || !reflect.DeepEqual(u.Referral, d) {
			t.Fatal("ambiguous lookup changed usage", err)
		}
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM np_users WHERE username='ambiguous-child'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("ambiguous lookup committed child", count, err)
	}
}

func TestPostgreSQLReferralLookupMigration(t *testing.T) {
	ctx, pool := openSetupIntegrationPool(t)
	if _, err := pool.Exec(ctx, `CREATE TABLE newpress_schema_migrations(version text PRIMARY KEY, checksum text NOT NULL DEFAULT '', applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	for _, name := range names {
		if name >= "0073_" {
			break
		}
		body, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(body)); err != nil {
			t.Fatal(name, err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO newpress_schema_migrations(version,checksum) VALUES($1,$2)`, name, fmt.Sprintf("%x", sha256.Sum256(body))); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := auth.HashPassword("Referral migration SQL password 2026")
	if err != nil {
		t.Fatal(err)
	}
	// Legacy bytes include malformed shapes allowed by the old JSON object
	// constraint. They cannot represent valid codes and must not block upgrade.
	for i, data := range []string{`{}`, `{"codes":null}`, `{"codes":{}}`, `{"codes":[null,3,{}, {"code":5}, {"code":"Case-Sensitive_邀请码"}]}`} {
		_, err := pool.Exec(ctx, `INSERT INTO np_users(username,email,password_hash,display_name,status,locale,version,created_at,updated_at,password_changed_at,referral)
			VALUES ($1,'',$2,'Migration owner','active','zh-CN',1,now(),now(),now(),$3)`, fmt.Sprintf("legacy-%d", i), hash, data)
		if err != nil {
			t.Fatal(err)
		}
	}
	var before string
	if err := pool.QueryRow(ctx, `SELECT jsonb_agg(referral ORDER BY id)::text FROM np_users`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal("repeat migration", err)
	}
	var after string
	if err := pool.QueryRow(ctx, `SELECT jsonb_agg(referral ORDER BY id)::text FROM np_users`).Scan(&after); err != nil || before != after {
		t.Fatal("migration rewrote private referral records", err)
	}
	var got []string
	if err := pool.QueryRow(ctx, `SELECT np_referral_code_hashes(referral) FROM np_users WHERE username='legacy-3'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{auth.RegistrationCodeHash("Case-Sensitive_邀请码")}) {
		t.Fatal("SQL hash differs from UTF-8 Go hash", got)
	}
	// Transaction rollback and direct updates keep the expression index current.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `UPDATE np_users SET referral='{"codes":[{"code":"temporary-code"}]}' WHERE username='legacy-0'`); err != nil {
		t.Fatal(err)
	}
	var count int
	query := `SELECT count(*) FROM np_users WHERE np_referral_code_hashes(referral) @> ARRAY[$1]::text[]`
	if err := tx.QueryRow(ctx, query, auth.RegistrationCodeHash("temporary-code")).Scan(&count); err != nil || count != 1 {
		t.Fatal("pending index update unavailable", count, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, query, auth.RegistrationCodeHash("temporary-code")).Scan(&count); err != nil || count != 0 {
		t.Fatal("rolled-back index entry survived", count, err)
	}
}

func TestPostgreSQLReferralLookupRechecksAfterOwnerWait(t *testing.T) {
	base := isolatedSessionPool(t)
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 0
	application := fmt.Sprintf("referral_lookup_wait_%d", time.Now().UnixNano())
	cfg.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	r := NewUserRepository(pool)
	if err := r.EnsureRoles(t.Context(), auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Referral lookup row wait password 2026")
	if err != nil {
		t.Fatal(err)
	}
	p := auth.DefaultReferralPolicy()
	p.Enabled = true
	for _, change := range []string{"disabled", "expired", "exhausted", "suspended", "canceled"} {
		t.Run(change, func(t *testing.T) {
			owner, err := r.CreateUser(t.Context(), auth.UserMutation{}, auth.UserInput{Username: "wait-owner-" + change, RoleSlugs: []string{"subscriber"}}, hash)
			if err != nil {
				t.Fatal(err)
			}
			d, err := r.GenerateReferral(t.Context(), owner.ID, p, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			holder, err := base.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(context.Background())
			if _, err := holder.Exec(t.Context(), `SELECT id FROM np_users WHERE id=$1 FOR UPDATE`, owner.ID); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := r.CreateUser(ctx, auth.UserMutation{}, auth.UserInput{Username: "wait-child-" + change, RoleSlugs: []string{"subscriber"}, ReferralHash: auth.RegistrationCodeHash(d.Codes[0].Code), ReferralPolicy: p}, hash)
				done <- err
			}()
			deadline := time.Now().Add(5 * time.Second)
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
					t.Fatal("registration did not wait for its owner", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("owner row wait was not observed")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if change == "canceled" {
				cancel()
			} else {
				status := auth.UserStatusActive
				switch change {
				case "disabled":
					d.Codes[0].Enabled = false
				case "expired":
					expires := time.Now().Add(-time.Second)
					d.Codes[0].ExpiresAt = &expires
				case "exhausted":
					d.Codes[0].Used = d.Codes[0].MaxUses
				case "suspended":
					status = auth.UserStatusSuspended
				}
				body, err := json.Marshal(d)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := holder.Exec(t.Context(), `UPDATE np_users SET referral=$2,status=$3 WHERE id=$1`, owner.ID, body, status); err != nil {
					t.Fatal(err)
				}
				if err := holder.Commit(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if change == "canceled" {
					if !errors.Is(err, context.Canceled) {
						t.Fatal("blocked owner lookup ignored cancellation", err)
					}
				} else if err == nil {
					t.Fatal("stale owner discovery bypassed current eligibility")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("registration stayed blocked after rejection")
			}
			var count int
			if err := base.QueryRow(t.Context(), `SELECT count(*) FROM np_users WHERE username=$1`, "wait-child-"+change).Scan(&count); err != nil || count != 0 {
				t.Fatal("rejected registration persisted", count, err)
			}
		})
	}
}
