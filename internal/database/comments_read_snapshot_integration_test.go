package database

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
)

func TestPostgreSQLCommentLiteralSearch(t *testing.T) {
	ctx := t.Context()
	pool := isolatedSessionPool(t)
	post, err := NewPostRepository(pool).Create(ctx, content.PostInput{Title: "Search", Slug: "comment-search"})
	if err != nil {
		t.Fatal(err)
	}
	pg := NewCommentRepository(pool)
	file, err := comment.NewFileStore("", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		store comment.Store
	}{{"file", file}, {"postgres", pg}} {
		t.Run(tc.name, func(t *testing.T) {
			marked, err := tc.store.Create(ctx, comment.CreateInput{PostID: post.ID, AuthorName: "Reader", AuthorEmail: "case@example.test", ContentSource: `Save 25% on sku_A\B`, Status: comment.StatusApproved})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tc.store.Create(ctx, comment.CreateInput{PostID: post.ID, AuthorName: "Other", AuthorEmail: "other@example.test", ContentSource: "Save 250 on skuXAB", Status: comment.StatusPending}); err != nil {
				t.Fatal(err)
			}
			for _, search := range []string{"%", "_", `\`, `sku_a\b`, "READER case@", "example.test save 25%"} {
				list, err := tc.store.ListAdmin(ctx, comment.Query{Search: search})
				if err != nil || list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != marked.ID || list.StatusCounts[comment.StatusPending] != 1 {
					t.Errorf("search %q: matches=%d, total=%d, counts=%v, err=%v", search, len(list.Items), list.Total, list.StatusCounts, err)
				}
			}
		})
	}
}

// The second connection commits after the reader consumes its first result.
func commentReaderDuring(t *testing.T, writer *pgxpool.Pool, prefix string, write func() error) *CommentRepository {
	t.Helper()
	ran := false
	var writeErr error
	cfg := writer.Config()
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.ConnConfig.Tracer = &snippetReadTrace{prefix: prefix, after: func() { ran = true; writeErr = write() }}
	reader, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	t.Cleanup(func() {
		if !ran || writeErr != nil {
			t.Errorf("concurrent write ran=%t: %v", ran, writeErr)
		}
	})
	return NewCommentRepository(reader)
}

func TestPostgreSQLCommentReadsUseOneSnapshot(t *testing.T) {
	for _, read := range []string{"approved", "admin", "summary", "revisions"} {
		t.Run(read, func(t *testing.T) {
			ctx := t.Context()
			pool := isolatedSessionPool(t)
			store := NewCommentRepository(pool)
			post, err := NewPostRepository(pool).Create(ctx, content.PostInput{Title: "Snapshot", Slug: "snapshot"})
			if err != nil {
				t.Fatal(err)
			}
			empty, err := store.Snapshot(ctx)
			if err != nil || empty.Total != 0 || !empty.UpdatedAt.Equal(time.Unix(0, 0)) {
				t.Fatalf("empty summary: %+v, %v", empty, err)
			}
			item, err := store.Create(ctx, comment.CreateInput{PostID: post.ID, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "Before", Status: comment.StatusApproved})
			if err != nil {
				t.Fatal(err)
			}
			moderate := func() error {
				_, err := store.ChangeStatus(ctx, item.ID, comment.Mutation{ExpectedVersion: item.Version, Actor: "Editor"}, comment.StatusSpam)
				return err
			}
			switch read {
			case "approved":
				reader := commentReaderDuring(t, pool, "SELECT count(*) FROM np_comments", moderate)
				items, total, err := reader.ListApproved(ctx, post.ID, 1, 0)
				if err != nil || total != 1 || len(items) != 1 || items[0].ID != item.ID {
					t.Errorf("approved page: rows=%d total=%d err=%v", len(items), total, err)
				}
				_, total, err = store.ListApproved(ctx, post.ID, 1, 0)
				if err != nil || total != 0 {
					t.Fatalf("fresh page: total=%d err=%v", total, err)
				}
			case "admin":
				reader := commentReaderDuring(t, pool, "SELECT count(*) FROM np_comments", moderate)
				q := comment.Query{Status: comment.StatusApproved, Limit: 1}
				list, err := reader.ListAdmin(ctx, q)
				if err != nil || len(list.Items) != 1 || list.Items[0].ID != item.ID || list.Total != 1 || list.StatusCounts[comment.StatusApproved] != 1 || list.StatusCounts[comment.StatusSpam] != 0 {
					t.Errorf("admin page: rows=%d total=%d counts=%v err=%v", len(list.Items), list.Total, list.StatusCounts, err)
				}
				list, err = store.ListAdmin(ctx, q)
				if err != nil || list.Total != 0 || list.StatusCounts[comment.StatusSpam] != 1 {
					t.Fatalf("fresh admin page: %+v %v", list, err)
				}
			case "summary":
				reader := commentReaderDuring(t, pool, "SELECT status,count(*)", func() error {
					_, err := pool.Exec(ctx, `UPDATE np_comments SET status='spam',updated_at=updated_at+interval '1 hour' WHERE id=$1`, item.ID)
					return err
				})
				snap, err := reader.Snapshot(ctx)
				if err != nil || snap.Total != 1 || snap.StatusCounts[comment.StatusApproved] != 1 || !snap.UpdatedAt.Equal(item.UpdatedAt) {
					t.Errorf("mixed summary: %+v, want update time %v, err=%v", snap, item.UpdatedAt, err)
				}
				next, err := store.Snapshot(ctx)
				if err != nil || next.StatusCounts[comment.StatusSpam] != 1 || !next.UpdatedAt.Equal(item.UpdatedAt.Add(time.Hour)) {
					t.Fatalf("fresh summary: %+v %v", next, err)
				}
			case "revisions":
				edited, err := store.Edit(ctx, item.ID, comment.Mutation{ExpectedVersion: item.Version, Actor: "Editor"}, comment.EditInput{AuthorName: item.AuthorName, AuthorEmail: item.AuthorEmail, ContentSource: "After"})
				if err != nil {
					t.Fatal(err)
				}
				reader := commentReaderDuring(t, pool, "SELECT EXISTS(SELECT 1 FROM np_comments", func() error {
					return store.Delete(ctx, item.ID, comment.Mutation{ExpectedVersion: edited.Version, Actor: "Editor"})
				})
				revs, err := reader.ListRevisions(ctx, item.ID, 1)
				if err != nil || len(revs) != 1 || revs[0].ContentSource != item.ContentSource {
					t.Errorf("revisions: %+v, %v", revs, err)
				}
				if _, err := store.ListRevisions(ctx, item.ID, 1); !errors.Is(err, comment.ErrNotFound) {
					t.Fatalf("fresh revisions: %v", err)
				}
			}
		})
	}
}
