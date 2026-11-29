package database

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
)

func TestPostgreSQLAccountCommentWithoutEmail(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("NEWPRESS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("NEWPRESS_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	admin, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := pgx.Identifier{fmt.Sprintf("comment_account_email_%d", time.Now().UnixNano())}.Sanitize()
	if _, err = admin.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if _, err := admin.Exec(cleanup, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Error(err)
		}
	}()
	config := admin.Config()
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	users := NewUserRepository(pool)
	if err = users.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Account comment integration password 2026")
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.CreateUser(ctx, auth.UserMutation{Actor: "integration"}, auth.UserInput{Username: "no-email-reader", DisplayName: "无邮箱读者", Status: auth.UserStatusActive, Locale: "zh-CN", RoleSlugs: []string{"subscriber"}}, hash)
	if err != nil {
		t.Fatal(err)
	}
	post, err := NewPostRepository(pool).Create(ctx, content.PostInput{Title: "Account comments", Slug: "account-comments"})
	if err != nil {
		t.Fatal(err)
	}
	store := NewCommentRepository(pool)
	original, err := store.Create(ctx, comment.CreateInput{PostID: post.ID, UserID: user.ID, AuthorName: user.DisplayName, ContentSource: "[得意][笑哭][点赞]", Status: comment.StatusPending})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := store.Edit(ctx, original.ID, comment.Mutation{ExpectedVersion: original.Version, Actor: "editor"}, comment.EditInput{AuthorName: original.AuthorName, ContentSource: "编辑后的无邮箱评论"})
	if err != nil {
		t.Fatal(err)
	}
	withEmail, err := store.Edit(ctx, original.ID, comment.Mutation{ExpectedVersion: edited.Version, Actor: "editor"}, comment.EditInput{AuthorName: original.AuthorName, AuthorEmail: "reader@example.test", ContentSource: "补填邮箱"})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.RestoreRevision(ctx, original.ID, 1, comment.Mutation{ExpectedVersion: withEmail.Version, Actor: "editor"})
	if err != nil || restored.AuthorEmail != "" || restored.ContentSource != original.ContentSource {
		t.Fatal(restored, err)
	}
	approved, err := store.ChangeStatus(ctx, original.ID, comment.Mutation{ExpectedVersion: restored.Version, Actor: "editor"}, comment.StatusApproved)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := NewCommentRepository(pool).Get(ctx, original.ID)
	if err != nil || loaded.Version != approved.Version || loaded.AuthorEmail != "" || loaded.UserID != user.ID || loaded.ContentSource != original.ContentSource {
		t.Fatal(loaded, err)
	}
	revisions, err := store.ListRevisions(ctx, original.ID, 20)
	if err != nil || len(revisions) != 3 {
		t.Fatal(revisions, err)
	}
	guest, err := store.Create(ctx, comment.CreateInput{PostID: post.ID, AuthorName: "访客", AuthorEmail: "guest@example.test", ContentSource: "访客评论"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Edit(ctx, guest.ID, comment.Mutation{ExpectedVersion: guest.Version, Actor: "editor"}, comment.EditInput{AuthorName: guest.AuthorName, ContentSource: guest.ContentSource})
	if comment.FieldErrors(err)["author_email"] == "" {
		t.Fatal("guest email requirement was lost", err)
	}
}
