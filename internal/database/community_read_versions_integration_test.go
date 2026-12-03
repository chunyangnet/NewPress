package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/community"
)

func TestPostgreSQLCommunityReadVersions(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := NewCommunityRepository(pool)
	actor := community.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	created, err := store.Apply(t.Context(), "read-versions", actor, community.Command{Action: "create", Key: "read-versions-create", Name: "Private circle", OwnerID: actor.ID, Visibility: "members", JoinPolicy: "open"}, now)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]int64{"read-versions": created.Version}
	t.Run("exact-and-missing", func(t *testing.T) {
		versions, err := store.ReadVersions(t.Context(), []string{"read-versions", "missing", "read-versions"})
		if err != nil || len(versions) != 1 || versions["read-versions"] != created.Version {
			t.Fatal(versions, err)
		}
		if err := community.CheckReadVersions(t.Context(), store, expected); err != nil {
			t.Fatal(err)
		}
		if err := community.CheckReadVersions(t.Context(), store, map[string]int64{"missing": 1}); !errors.Is(err, community.ErrConflict) {
			t.Fatal(err)
		}
	})
	t.Run("mutation-invalidates", func(t *testing.T) {
		result, err := store.Apply(t.Context(), "read-versions", actor, community.Command{Action: "topic", Key: "read-versions-topic", Version: created.Version, Title: "Private topic", Body: "Body", Kind: "discussion"}, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := community.CheckReadVersions(t.Context(), store, expected); !errors.Is(err, community.ErrConflict) {
			t.Fatal(err)
		}
		expected["read-versions"] = result.Version
		if err := community.CheckReadVersions(t.Context(), store, expected); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("connection-wait-cancellation", func(t *testing.T) {
		held, err := pool.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer held.Release()
		// Empty and oversized requests must not wait for an unnecessary connection.
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if v, err := store.ReadVersions(ctx, nil); err != nil || len(v) != 0 {
			t.Fatal(v, err)
		}
		if _, err := store.ReadVersions(ctx, make([]string, community.MaxCircles+1)); !errors.Is(err, community.ErrCapacity) {
			t.Fatal(err)
		}
		v, err := store.ReadVersions(ctx, []string{"read-versions"})
		if !errors.Is(err, context.DeadlineExceeded) || len(v) != 0 {
			t.Fatal(v, err)
		}
	})
	t.Run("cancelled-and-recovered", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if v, err := store.ReadVersions(ctx, nil); !errors.Is(err, context.Canceled) || len(v) != 0 {
			t.Fatal(v, err)
		}
		if err := community.CheckReadVersions(t.Context(), store, expected); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		if _, err := pool.Exec(t.Context(), `DELETE FROM np_community_circles WHERE slug=$1`, "read-versions"); err != nil {
			t.Fatal(err)
		}
		if err := community.CheckReadVersions(t.Context(), store, expected); !errors.Is(err, community.ErrConflict) {
			t.Fatal(err)
		}
	})
}
