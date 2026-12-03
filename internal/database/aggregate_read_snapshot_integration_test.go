package database

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/audit"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/messaging"
	"newpress.local/newpress/internal/navigation"
)

// The writer commits on its own connection after the first result is consumed.
func snapshotReaderAfter(t *testing.T, writer *pgxpool.Pool, prefix string, apply func() error) *pgxpool.Pool {
	t.Helper()
	cfg := writer.Config()
	cfg.MinConns, cfg.MaxConns = 0, 1
	var applied bool
	var writeErr error
	cfg.ConnConfig.Tracer = &snippetReadTrace{prefix: prefix, after: func() { applied = true; writeErr = apply() }}
	reader, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	t.Cleanup(func() {
		if !applied || writeErr != nil {
			t.Errorf("concurrent commit ran=%t, err=%v", applied, writeErr)
		}
	})
	return reader
}

func TestPostgreSQLAggregateReadSnapshot(t *testing.T) {
	t.Run("audit", func(t *testing.T) {
		ctx := t.Context()
		writer := isolatedSessionPool(t)
		q := audit.Query{Action: "snapshot.audit", Limit: 1}
		reader := snapshotReaderAfter(t, writer, "SELECT count(*) FROM np_audit_events", func() error {
			_, err := writer.Exec(ctx, "INSERT INTO np_audit_events(action,object_type) VALUES('snapshot.audit','test')")
			return err
		})
		page, err := NewAuditReader(reader).List(ctx, q)
		if err != nil || page.Total != 0 || len(page.Events) != 0 {
			t.Errorf("snapshot total=%d rows=%d err=%v", page.Total, len(page.Events), err)
		}
		fresh, err := NewAuditReader(writer).List(ctx, q)
		if err != nil || fresh.Total != 1 || len(fresh.Events) != 1 {
			t.Errorf("fresh total=%d rows=%d err=%v", fresh.Total, len(fresh.Events), err)
		}
	})
	t.Run("messages", func(t *testing.T) {
		ctx := t.Context()
		w := isolatedSessionPool(t)
		var ids [2]int64
		for i := range ids {
			name := fmt.Sprintf("snapshot-peer-%d", i)
			if err := w.QueryRow(ctx, "INSERT INTO np_users(username,email,password_hash) VALUES($1,$2,'unused-test-hash') RETURNING id", name, name+"@example.test").Scan(&ids[i]); err != nil {
				t.Fatal(err)
			}
		}
		store := NewMessagingRepository(w)
		m, err := store.Send(ctx, messaging.Input{SenderID: ids[0], RecipientID: ids[1], Nonce: "snapshot-message-nonce", Content: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		reader := snapshotReaderAfter(t, w, "SELECT COALESCE(max(id),0) FROM np_messages", func() error { return store.Read(ctx, ids[1], ids[0], m.ID) })
		page, err := NewMessagingRepository(reader).Messages(ctx, ids[0], ids[1], messaging.MessageQuery{})
		if err != nil || len(page.Items) != 1 || page.Items[0].ReadAt != nil || page.ReadThrough != 0 {
			t.Errorf("snapshot readThrough=%d rows=%d err=%v", page.ReadThrough, len(page.Items), err)
		}
		fresh, err := store.Messages(ctx, ids[0], ids[1], messaging.MessageQuery{})
		if err != nil || len(fresh.Items) != 1 || fresh.Items[0].ReadAt == nil || fresh.ReadThrough != m.ID {
			t.Errorf("fresh readThrough=%d rows=%d err=%v", fresh.ReadThrough, len(fresh.Items), err)
		}
	})
	t.Run("post revisions", func(t *testing.T) {
		ctx := t.Context()
		w := isolatedSessionPool(t)
		store := NewPostRepository(w)
		post, err := store.Create(ctx, content.PostInput{Title: "Snapshot", Slug: "snapshot"})
		if err != nil {
			t.Fatal(err)
		}
		reader := snapshotReaderAfter(t, w, "SELECT EXISTS(SELECT 1 FROM np_posts", func() error { _, err := w.Exec(ctx, "DELETE FROM np_posts WHERE id=$1", post.ID); return err })
		rows, err := NewPostRepository(reader).ListRevisions(ctx, post.ID, 10)
		if err != nil || len(rows) != 1 || rows[0].Version != post.Version {
			t.Errorf("snapshot versions=%d err=%v", len(rows), err)
		}
		if _, err := store.ListRevisions(ctx, post.ID, 10); !errors.Is(err, content.ErrNotFound) {
			t.Errorf("fresh error=%v", err)
		}
	})
	for _, kind := range []string{"list", "get", "location"} {
		t.Run("navigation "+kind, func(t *testing.T) {
			ctx := t.Context()
			w := isolatedSessionPool(t)
			store := NewNavigationRepository(w)
			menu, err := store.Create(ctx, navigation.MenuInput{Name: "Snapshot", Slug: "snapshot", Locations: []string{navigation.LocationPrimary}}, "editor")
			if err != nil {
				t.Fatal(err)
			}
			prefix := "SELECT " + navigationMenuColumns + " FROM np_navigation_menus"
			if kind == "location" {
				prefix = "SELECT menu_id FROM np_navigation_locations"
			}
			reader := NewNavigationRepository(snapshotReaderAfter(t, w, prefix, func() error {
				return store.Delete(ctx, menu.ID, navigation.Mutation{ExpectedVersion: menu.Version, Actor: "editor"})
			}))
			var got navigation.Menu
			switch kind {
			case "list":
				var list []navigation.Menu
				list, err = reader.List(ctx)
				if err == nil && len(list) == 1 {
					got = list[0]
				}
			case "get":
				got, err = reader.Get(ctx, menu.ID)
			case "location":
				got, err = reader.GetLocation(ctx, navigation.LocationPrimary)
			}
			if err != nil || got.ID != menu.ID || len(got.Locations) != 1 || got.Locations[0] != navigation.LocationPrimary {
				t.Errorf("snapshot id=%d locations=%v err=%v", got.ID, got.Locations, err)
			}
			if _, err := store.Get(ctx, menu.ID); !errors.Is(err, navigation.ErrNotFound) {
				t.Errorf("fresh error=%v", err)
			}
		})
	}
}
