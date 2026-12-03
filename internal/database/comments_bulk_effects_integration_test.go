package database

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
)

type commentLogTrace struct{ direct, batches int }

func (tr *commentLogTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "INSERT INTO np_outbox") || strings.HasPrefix(data.SQL, "INSERT INTO np_audit_events") {
		tr.direct++
	}
	return ctx
}
func (*commentLogTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (tr *commentLogTrace) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	tr.batches++
	return ctx
}
func (*commentLogTrace) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*commentLogTrace) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

func TestPostgreSQLBulkCommentModerationEffects(t *testing.T) {
	ctx := t.Context()
	writer := isolatedSessionPool(t)
	store := NewCommentRepository(writer)
	post, err := NewPostRepository(writer).Create(ctx, content.PostInput{Title: "Bulk moderation", Slug: "bulk-moderation-effects"})
	if err != nil {
		t.Fatal(err)
	}
	change := comment.BulkStatusChange{Actor: "Moderator", Status: comment.StatusApproved}
	for range comment.MaxBulkMutations {
		item, err := store.Create(ctx, comment.CreateInput{PostID: post.ID, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "Please review", Status: comment.StatusPending})
		if err != nil {
			t.Fatal(err)
		}
		change.Items = append(change.Items, comment.BulkMutation{ID: item.ID, ExpectedVersion: item.Version})
	}
	// Reject the last audit entry, after the preceding comments' effects ran.
	if _, err := writer.Exec(ctx, fmt.Sprintf(`ALTER TABLE np_audit_events ADD CONSTRAINT last_moderation_entry CHECK (action <> 'comment.status.approved' OR object_id <> '%d')`, change.Items[len(change.Items)-1].ID)); err != nil {
		t.Fatal(err)
	}
	before := commentAuthorityPGState(t, writer)
	if _, err := store.BulkChangeStatus(ctx, change); err == nil {
		t.Fatal("expected the final audit entry to fail")
	}
	after := commentAuthorityPGState(t, writer)
	if !slices.Equal(before, after) {
		t.Fatal("a failed audit entry left comments, notifications or audit records changed")
	}
	if _, err := writer.Exec(ctx, `ALTER TABLE np_audit_events DROP CONSTRAINT last_moderation_entry`); err != nil {
		t.Fatal(err)
	}
	cfg := writer.Config()
	trace := &commentLogTrace{}
	cfg.ConnConfig.Tracer = trace
	measured, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer measured.Close()
	items, err := NewCommentRepository(measured).BulkChangeStatus(ctx, change)
	if err != nil || len(items) != len(change.Items) {
		t.Fatalf("updated %d items: %v", len(items), err)
	}
	for i, item := range items {
		if item.ID != change.Items[i].ID || item.Version != 2 || item.Status != change.Status {
			t.Fatalf("wrong result at %d: id=%d version=%d status=%s", i, item.ID, item.Version, item.Status)
		}
	}
	var auditRows, notified int
	err = writer.QueryRow(ctx, `SELECT (SELECT count(DISTINCT c.id) FROM np_comments c JOIN np_audit_events a ON a.object_id=c.id::text
        WHERE a.action='comment.status.approved' AND a.actor_label='Moderator' AND a.metadata->>'from'='pending' AND (a.metadata->>'bulk_size')::int=$1),
        (SELECT count(DISTINCT c.id) FROM np_comments c JOIN np_outbox o ON (o.payload->>'object_id')::bigint=c.id
        WHERE o.topic='notification.comment' AND o.payload->>'kind'='comment_public' AND o.payload->>'version'='2')`, len(items)).Scan(&auditRows, &notified)
	if err != nil || auditRows != len(items) || notified != len(items) {
		t.Fatalf("audit=%d notifications=%d err=%v", auditRows, notified, err)
	}
	t.Logf("%d approved comments: %d individual effect inserts, %d driver batches", len(items), trace.direct, trace.batches)
	if trace.direct+trace.batches > 2 {
		t.Errorf("effect writes took %d distinct driver calls", trace.direct+trace.batches)
	}
}
