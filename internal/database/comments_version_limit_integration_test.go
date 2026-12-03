package database

import (
	"errors"
	"math"
	"slices"
	"testing"

	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
)

func TestPostgreSQLCommentVersionExhaustion(t *testing.T) {
	ctx := t.Context()
	pool := isolatedSessionPool(t)
	store := NewCommentRepository(pool)
	post, err := NewPostRepository(pool).Create(ctx, content.PostInput{Title: "Versions", Slug: "comment-versions"})
	if err != nil {
		t.Fatal(err)
	}
	input := comment.CreateInput{PostID: post.ID, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "First", Status: comment.StatusPending}
	other, err := store.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	item, err := store.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	edit := comment.EditInput{AuthorName: item.AuthorName, AuthorEmail: item.AuthorEmail, ContentSource: "Second"}
	item, err = store.Edit(ctx, item.ID, comment.Mutation{ExpectedVersion: item.Version, Actor: "Editor"}, edit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE np_comments SET version=$2 WHERE id=$1`, item.ID, int64(math.MaxInt64-1)); err != nil {
		t.Fatal(err)
	}
	m := comment.Mutation{ExpectedVersion: math.MaxInt64 - 1, Actor: "Editor"}
	item, err = store.ChangeStatus(ctx, item.ID, m, comment.StatusSpam)
	if err != nil || item.Version != math.MaxInt64 {
		t.Fatalf("last increment: %d, %v", item.Version, err)
	}
	m.ExpectedVersion = item.Version
	if got, err := store.Edit(ctx, item.ID, m, edit); err != nil || got.Version != item.Version {
		t.Fatalf("unchanged edit: %d, %v", got.Version, err)
	}
	edit.ContentSource = "Third"
	before := commentAuthorityPGState(t, pool)
	if _, err := store.Edit(ctx, item.ID, m, edit); !errors.Is(err, comment.ErrVersionConflict) {
		t.Errorf("edit: %v", err)
	}
	if _, err := store.RestoreRevision(ctx, item.ID, 1, m); !errors.Is(err, comment.ErrVersionConflict) {
		t.Errorf("restore: %v", err)
	}
	if _, err := store.ChangeStatus(ctx, item.ID, m, comment.StatusApproved); !errors.Is(err, comment.ErrVersionConflict) {
		t.Errorf("moderation: %v", err)
	}
	if _, err := store.BulkChangeStatus(ctx, comment.BulkStatusChange{Items: []comment.BulkMutation{{ID: other.ID, ExpectedVersion: other.Version}, {ID: item.ID, ExpectedVersion: item.Version}}, Status: comment.StatusApproved}); !errors.Is(err, comment.ErrVersionConflict) {
		t.Errorf("bulk moderation: %v", err)
	}
	if after := commentAuthorityPGState(t, pool); !slices.Equal(after, before) {
		t.Errorf("rejected writes changed stored rows")
	}
	got, err := store.Get(ctx, other.ID)
	if err != nil || got.Version != other.Version || got.Status != other.Status {
		t.Errorf("bulk moderation changed neighbor: %d, %s, %v", got.Version, got.Status, err)
	}
}
