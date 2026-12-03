package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
)

type referralQueryCapture struct{ sql string }

func (c *referralQueryCapture) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	c.sql = data.SQL
	return ctx
}
func (*referralQueryCapture) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgreSQLReferralCountAndIndexProjection(t *testing.T) {
	base := isolatedSessionPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	hash, err := auth.HashPassword("Referral count SQL password 2026")
	if err != nil {
		t.Fatal(err)
	}
	// A sparse owner distribution lets the planner choose the existing partial
	// index naturally. No enable_seqscan override or index-name-only SQL test.
	_, err = base.Exec(ctx, `INSERT INTO np_users(username,email,password_hash,display_name,status,locale,version,created_at,updated_at,password_changed_at,bio,referral)
		SELECT 'referral-cost-'||g,'',$1,'Synthetic invitee',CASE WHEN g%1000=0 THEN 'suspended' ELSE 'active' END,'zh-CN',1,now(),now(),now(),repeat('b',160),
		CASE WHEN g%100=0 THEN jsonb_build_object('inviter_id',7) WHEN g%99=0 THEN jsonb_build_object('inviter_id',8) ELSE '{}'::jsonb END
		FROM generate_series(1,20000) g`, hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = base.Exec(ctx, `ANALYZE np_users`); err != nil {
		t.Fatal(err)
	}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 0
	capture := &referralQueryCapture{}
	cfg.ConnConfig.Tracer = capture
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo := NewUserRepository(pool)
	explain := func(label, query string) {
		t.Helper()
		var plan json.RawMessage
		if err := base.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, "7").Scan(&plan); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s plan: %s", label, plan)
		if !strings.Contains(string(plan), "np_users_referrer_idx") {
			t.Errorf("%s query cannot use the existing referrer partial index for this sparse owner", label)
		}
	}
	users, err := repo.ReferralUsers(ctx, 7)
	if err != nil || len(users) != 200 {
		t.Fatal("referral list changed", len(users), err)
	}
	explain("list", capture.sql)
	counter, ok := any(repo).(interface {
		CountReferralUsers(context.Context, int64) (int, error)
	})
	if !ok {
		t.Error("repository has no count projection and must hydrate private account records")
		return
	}
	count, err := counter.CountReferralUsers(ctx, 7)
	if err != nil || count != len(users) {
		t.Fatal("count differs from list", count, len(users), err)
	}
	countQuery := capture.sql
	if !strings.Contains(strings.ToLower(countQuery), "count(*)") || strings.Contains(countQuery, "password_hash") {
		t.Fatal("count query fetches complete account records")
	}
	explain("count", countQuery)
	count, err = counter.CountReferralUsers(ctx, 999999)
	if err != nil || count != 0 {
		t.Fatal("empty count", count, err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	waitCtx, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	_, err = counter.CountReferralUsers(waitCtx, 7)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("count waits indefinitely for a connection", err)
	}
	t.Log(fmt.Sprintf("count=%d rows, preserved suspended accounts, canceled pool wait", len(users)))
}
