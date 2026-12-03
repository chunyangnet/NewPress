package database

import (
	"strings"
	"testing"

	"newpress.local/newpress/internal/content"
)

func TestPostgreSQLBindingReturnsCommittedUser(t *testing.T) {
	ctx := t.Context()
	writer := isolatedSessionPool(t)
	var id, version int64
	if err := writer.QueryRow(ctx, `INSERT INTO np_users(username,email,password_hash,display_name) VALUES('bind-result','bind@example.test','fixture','Before') RETURNING id,version`).Scan(&id, &version); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, `INSERT INTO np_user_roles(user_id,role_id) SELECT $1,id FROM np_roles WHERE slug='subscriber'`, id); err != nil {
		t.Fatal(err)
	}
	reader := snapshotReaderAfter(t, writer, "commit", func() error {
		_, err := writer.Exec(ctx, `UPDATE np_users SET version=version+1,display_name='After' WHERE id=$1`, id)
		return err
	})
	key := strings.Repeat("a", 64)
	bound, err := NewUserRepository(reader).UpdateOAuthBinding(ctx, id, version, "github", key)
	if err != nil {
		t.Fatal(err)
	}
	if bound.Version != version+1 || bound.DisplayName != "Before" || bound.OAuthBindings["github"] != key || len(bound.Roles) != 1 {
		t.Errorf("binding response has version %d, name %q, roles %d", bound.Version, bound.DisplayName, len(bound.Roles))
	}
	fresh, err := NewUserRepository(writer).GetUser(ctx, id)
	if err != nil || fresh.Version != version+2 || fresh.DisplayName != "After" {
		t.Fatalf("next read got version %d, name %q, err=%v", fresh.Version, fresh.DisplayName, err)
	}
	unchanged, err := NewUserRepository(writer).UpdateOAuthBinding(ctx, id, fresh.Version, "github", key)
	if err != nil || unchanged.Version != fresh.Version || len(unchanged.Roles) != 1 {
		t.Errorf("unchanged binding has version %d, roles %d, err=%v", unchanged.Version, len(unchanged.Roles), err)
	}
}

func TestPostgreSQLSeedRollbackAndRetry(t *testing.T) {
	ctx := t.Context()
	pool := isolatedSessionPool(t)
	if _, err := pool.Exec(ctx, `ALTER TABLE np_post_revisions ADD CONSTRAINT fixture_revision_failure CHECK (post_version <> 1)`); err != nil {
		t.Fatal(err)
	}
	if err := SeedDemo(ctx, pool); err == nil {
		t.Fatal("initial revision rejection was ignored")
	}
	var posts, users int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM np_posts),(SELECT count(*) FROM np_users WHERE status='system')`).Scan(&posts, &users); err != nil {
		t.Fatal(err)
	}
	if posts != 0 || users != 0 {
		t.Errorf("failed seed left %d posts and %d system users", posts, users)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE np_post_revisions DROP CONSTRAINT fixture_revision_failure`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := SeedDemo(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	var revisions, complete int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM np_posts), count(*), count(*) FILTER (WHERE jsonb_array_length(snapshot->'categories')>0 AND (snapshot->>'author_id')::bigint=0) FROM np_post_revisions`).Scan(&posts, &revisions, &complete); err != nil {
		t.Fatal(err)
	}
	want := len(content.NewMemoryRepository(true).PostsForSeed())
	if posts != want || revisions != want || complete != want {
		t.Errorf("after retry: %d posts, %d revisions, %d attributed and hydrated, want %d each", posts, revisions, complete, want)
	}
}

func TestPostgreSQLSeedPreservesExistingAccount(t *testing.T) {
	ctx := t.Context()
	pool := isolatedSessionPool(t)
	if _, err := pool.Exec(ctx, `INSERT INTO np_users(username,email,password_hash,display_name) VALUES('newpress','real@example.test','fixture','Existing member')`); err != nil {
		t.Fatal(err)
	}
	if err := SeedDemo(ctx, pool); err == nil {
		t.Fatal("existing account was used as a demo author")
	}
	var name string
	var posts int
	if err := pool.QueryRow(ctx, `SELECT display_name,(SELECT count(*) FROM np_posts) FROM np_users WHERE username='newpress'`).Scan(&name, &posts); err != nil {
		t.Fatal(err)
	}
	if name != "Existing member" || posts != 0 {
		t.Fatalf("got name %q and %d posts", name, posts)
	}
}
