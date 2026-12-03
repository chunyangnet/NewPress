package database

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/community"
)

func communityAuthorityRows(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	values := make([]string, 2)
	for i, table := range []string{"np_community_circles", "np_audit_events"} {
		if err := pool.QueryRow(t.Context(), `SELECT COALESCE(jsonb_agg(row ORDER BY row::text),'[]'::jsonb)::text FROM (SELECT to_jsonb(t) AS row FROM `+table+` t) data`).Scan(&values[i]); err != nil {
			t.Fatal(err)
		}
	}
	return values
}

func TestPostgreSQLCommunityWriteActorOneConnection(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewCommunityRepository(pool), currencyAuthorityManager(t, pool)
	owner := community.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	for _, operation := range []string{"create", "topic", "replay"} {
		for _, outcome := range []string{"denied-entry", "denied-commit", "cancel-commit", "allowed"} {
			t.Run(operation+"/"+outcome, func(t *testing.T) {
				slug := operation + "-" + outcome
				create := community.Command{Action: "create", Key: "authority-create-key", Name: "Authority circle", JoinPolicy: "open", Visibility: "members", OwnerID: owner.ID}
				cmd := create
				if operation != "create" {
					first, err := store.Apply(t.Context(), slug, owner, create, now)
					if err != nil {
						t.Fatal(err)
					}
					cmd = community.Command{Action: "topic", Key: "authority-topic-key", Version: first.Version, Title: "Private topic", Body: "Body", Kind: "discussion"}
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
				before := communityAuthorityRows(t, pool)
				parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				checks, denied := 0, errors.New("session no longer permitted")
				ctx := community.WithWriteActor(parent, func(bound context.Context) (community.Actor, error) {
					checks++
					if authorizationQueries(bound, pool) == pool {
						t.Error("authorization did not reuse held connection")
					}
					if _, err := manager.ResolveSession(bound, token); err != nil {
						return community.Actor{}, err
					}
					if outcome == "denied-entry" || outcome == "denied-commit" && checks == 2 {
						return community.Actor{}, denied
					}
					if outcome == "cancel-commit" && checks == 2 {
						cancel()
					}
					return owner, nil
				})
				result, err := store.Apply(ctx, slug, owner, cmd, now)
				after := communityAuthorityRows(t, pool)
				if outcome == "allowed" {
					if err != nil || result.Replay != (operation == "replay") {
						t.Fatal("authorized transaction failed", result, err, checks)
					}
					if (operation == "replay") != reflect.DeepEqual(before, after) {
						t.Fatal("allowed write/replay changed unexpected rows")
					}
				} else {
					want := denied
					if outcome == "cancel-commit" {
						want = context.Canceled
					}
					if !errors.Is(err, want) || result != (community.Result{}) || !reflect.DeepEqual(before, after) {
						t.Fatal("rejected transaction changed circles, receipts or audit", result, err, checks, fmt.Sprint(before == nil))
					}
				}
			})
		}
	}
}

func TestPostgreSQLCommunityWriteActorRowWait(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	application := fmt.Sprintf("community-authority-%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewCommunityRepository(pool), currencyAuthorityManager(t, pool)
	owner := community.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	created, err := store.Apply(t.Context(), "row-wait", owner, community.Command{Action: "create", Key: "authority-row-create", Name: "Row wait", OwnerID: owner.ID, JoinPolicy: "open", Visibility: "members"}, now)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.AuthenticateContext(t.Context(), "row-wait", "currency-user-0", "Isolated currency integration password")
	if err != nil {
		t.Fatal(err)
	}
	before := communityAuthorityRows(t, pool)
	blocker, err := base.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	if _, err := blocker.Exec(t.Context(), `SELECT slug FROM np_community_circles WHERE slug='row-wait' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	guarded := community.WithWriteActor(ctx, func(bound context.Context) (community.Actor, error) {
		if _, err := manager.ResolveSession(bound, token); err != nil {
			return community.Actor{}, err
		}
		return owner, nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := store.Apply(guarded, "row-wait", owner, community.Command{Action: "topic", Key: "authority-row-topic", Version: created.Version, Title: "Topic", Body: "Body", Kind: "discussion"}, now)
		done <- err
	}()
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
		t.Fatal("request did not enter PostgreSQL row lock wait")
	}
	if err := currencyAuthorityManager(t, base.pool).RevokeSessionContext(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if err := blocker.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatal("revoked row waiter was accepted", err)
	}
	if !reflect.DeepEqual(before, communityAuthorityRows(t, pool)) {
		t.Fatal("revoked row waiter changed circle or audit")
	}
}
