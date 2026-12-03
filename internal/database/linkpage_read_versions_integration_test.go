package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/linkpage"
)

func TestPostgreSQLLinkPageReadVersions(t *testing.T) {
	base, _, ids := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := NewLinkPageRepository(pool)
	actor := linkpage.Actor{ID: ids[0], Admin: true}
	now := time.Now().UTC()
	settings := linkpage.Defaults()
	created, err := store.Apply(t.Context(), "read-versions", actor, linkpage.Command{Action: "create", Key: "pg-read-versions-create", Settings: &settings, ExpectedUserID: actor.ID}, now)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]int64{"read-versions": created.Version}
	t.Run("exact-and-missing", func(t *testing.T) {
		versions, err := store.ReadVersions(t.Context(), []string{"read-versions", "missing", "read-versions"})
		if err != nil || len(versions) != 1 || versions["read-versions"] != created.Version {
			t.Fatal(versions, err)
		}
		if err := linkpage.CheckReadVersions(t.Context(), store, expected); err != nil {
			t.Fatal(err)
		}
		if err := linkpage.CheckReadVersions(t.Context(), store, map[string]int64{"missing": 1}); !errors.Is(err, linkpage.ErrConflict) {
			t.Fatal(err)
		}
	})
	t.Run("content-and-settings-mutations", func(t *testing.T) {
		settings.Enabled = false
		for _, cmd := range []linkpage.Command{
			{Action: "save_item", Item: &linkpage.Item{Name: "Example", URL: "https://example.com/", Enabled: true}},
			{Action: "configure", Settings: &settings},
			{Action: "delete_item", ItemID: 1},
		} {
			cmd.Key, cmd.Version, cmd.ExpectedUserID = "pg-version-"+cmd.Action, expected["read-versions"], actor.ID
			result, err := store.Apply(t.Context(), "read-versions", actor, cmd, now)
			if err != nil {
				t.Fatal(err)
			}
			if err := linkpage.CheckReadVersions(t.Context(), store, expected); !errors.Is(err, linkpage.ErrConflict) {
				t.Fatal(cmd.Action, err)
			}
			expected["read-versions"] = result.Version
			if err := linkpage.CheckReadVersions(t.Context(), store, expected); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("connection-wait-cancellation", func(t *testing.T) {
		held, err := pool.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer held.Release()
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if v, err := store.ReadVersions(ctx, nil); err != nil || len(v) != 0 {
			t.Fatal(v, err)
		}
		if _, err := store.ReadVersions(ctx, make([]string, linkpage.MaxBoards+1)); !errors.Is(err, linkpage.ErrCapacity) {
			t.Fatal(err)
		}
		if v, err := store.ReadVersions(ctx, []string{"read-versions"}); !errors.Is(err, context.DeadlineExceeded) || len(v) != 0 {
			t.Fatal(v, err)
		}
	})
	t.Run("cancelled-and-recovered", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if v, err := store.ReadVersions(ctx, nil); !errors.Is(err, context.Canceled) || len(v) != 0 {
			t.Fatal(v, err)
		}
		if err := linkpage.CheckReadVersions(t.Context(), store, expected); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("committed-versions-only", func(t *testing.T) {
		tx, err := base.pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(context.Background())
		if _, err := tx.Exec(t.Context(), `UPDATE np_link_pages SET version=version+1 WHERE slug='read-versions'`); err != nil {
			t.Fatal(err)
		}
		if err := linkpage.CheckReadVersions(t.Context(), store, expected); err != nil {
			t.Fatal("uncommitted version visible", err)
		}
		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		if _, err := pool.Exec(t.Context(), `DELETE FROM np_link_pages WHERE slug='read-versions'`); err != nil {
			t.Fatal(err)
		}
		if err := linkpage.CheckReadVersions(t.Context(), store, expected); !errors.Is(err, linkpage.ErrConflict) {
			t.Fatal(err)
		}
	})
}
