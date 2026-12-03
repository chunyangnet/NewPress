package database

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
)

func commentAuthorityPGState(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	var values []string
	for _, table := range []string{"np_comments", "np_comment_revisions", "np_comment_submissions", "np_audit_events", "np_outbox"} {
		var value string
		// The table names are fixed above. Canonical JSON orders every row by
		// its serialized value, including tables with composite primary keys.
		err := pool.QueryRow(t.Context(), `SELECT COALESCE(jsonb_agg(row ORDER BY row::text),'[]'::jsonb)::text FROM (SELECT to_jsonb(t) AS row FROM `+table+` t) data`).Scan(&value)
		if err != nil {
			t.Fatal(err)
		}
		values = append(values, value)
	}
	return values
}

// Requires NEWPRESS_TEST_DATABASE_URL; uses an isolated schema. This verifies
// rollback of real rows and reuse of a single connection during authorization.
func TestPostgreSQLCommentWriteAuthorityOneConnection(t *testing.T) {
	base, _, _ := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewCommentRepository(pool), currencyAuthorityManager(t, pool)
	post, err := NewPostRepository(pool).Create(t.Context(), content.PostInput{Title: "Comment authority", Slug: "comment-authority"})
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"create", "create-once", "edit", "restore", "reply", "status", "bulk", "delete"} {
		t.Run(operation, func(t *testing.T) {
			input := comment.CreateInput{PostID: post.ID, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "Original", Status: comment.StatusApproved}
			c, err := store.Create(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			c, err = store.Edit(t.Context(), c.ID, comment.Mutation{ExpectedVersion: c.Version, Actor: "editor"}, comment.EditInput{AuthorName: c.AuthorName, AuthorEmail: c.AuthorEmail, ContentSource: "Second revision"})
			if err != nil {
				t.Fatal(err)
			}
			key := fmt.Sprintf("%x", sha256.Sum256([]byte(operation)))
			request := comment.Submission{Key: key, Fingerprint: key, Input: input}
			mutation := comment.Mutation{ExpectedVersion: c.Version, Actor: "moderator"}
			run := func(ctx context.Context) error {
				var err error
				switch operation {
				case "create":
					_, err = store.Create(ctx, input)
				case "create-once":
					_, err = store.CreateOnce(ctx, request)
				case "edit":
					_, err = store.Edit(ctx, c.ID, mutation, comment.EditInput{AuthorName: c.AuthorName, AuthorEmail: c.AuthorEmail, ContentSource: "Third revision"})
				case "restore":
					_, err = store.RestoreRevision(ctx, c.ID, 1, mutation)
				case "reply":
					_, err = store.Reply(ctx, comment.ReplyInput{ParentID: c.ID, ExpectedParentVersion: c.Version, AuthorName: "Staff", AuthorEmail: "staff@example.test", ContentSource: "Staff reply", Actor: "moderator"})
				case "status":
					_, err = store.ChangeStatus(ctx, c.ID, mutation, comment.StatusSpam)
				case "bulk":
					_, err = store.BulkChangeStatus(ctx, comment.BulkStatusChange{Items: []comment.BulkMutation{{ID: c.ID, ExpectedVersion: c.Version}}, Status: comment.StatusSpam, Actor: "moderator"})
				case "delete":
					err = store.Delete(ctx, c.ID, mutation)
				}
				return err
			}
			token, _, err := manager.AuthenticateContext(t.Context(), operation, "currency-user-0", "Isolated currency integration password")
			if err != nil {
				t.Fatal(err)
			}
			before, denied := commentAuthorityPGState(t, pool), errors.New("permission revoked before commit")
			finalCheck := 2
			if operation == "create" {
				finalCheck = 1
			}
			checks := 0
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			guarded := comment.WithWriteAuthorization(ctx, func(bound context.Context) error {
				checks++
				if _, err := manager.ResolveSession(bound, token); err != nil {
					return err
				}
				if checks == finalCheck {
					return denied
				}
				return nil
			})
			err = run(guarded)
			cancel()
			if !errors.Is(err, denied) || checks != finalCheck || !reflect.DeepEqual(before, commentAuthorityPGState(t, pool)) {
				t.Fatal("final denial did not roll back comments, history, audit, receipts and outbox", checks, err)
			}
			ctx, cancel = context.WithTimeout(t.Context(), 8*time.Second)
			guarded = comment.WithWriteAuthorization(ctx, func(bound context.Context) error { _, err := manager.ResolveSession(bound, token); return err })
			err = run(guarded)
			cancel()
			if err != nil || reflect.DeepEqual(before, commentAuthorityPGState(t, pool)) {
				t.Fatal("authorized retry failed with one connection", err)
			}
			if operation == "create-once" {
				committed := commentAuthorityPGState(t, pool)
				if err := manager.RevokeSessionContext(t.Context(), token); err != nil {
					t.Fatal(err)
				}
				ctx, cancel = context.WithTimeout(t.Context(), 8*time.Second)
				guarded = comment.WithWriteAuthorization(ctx, func(bound context.Context) error { _, err := manager.ResolveSession(bound, token); return err })
				err = run(guarded)
				cancel()
				if !errors.Is(err, auth.ErrSessionNotFound) || !reflect.DeepEqual(committed, commentAuthorityPGState(t, pool)) {
					t.Fatal("revoked replay bypassed authority", err)
				}
			}
		})
	}
}

func TestPostgreSQLCommentWriteAuthorityAfterRowWait(t *testing.T) {
	base, _, _ := currencyPostgres(t)
	config := base.pool.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	application := fmt.Sprintf("comment_authority_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, manager := NewCommentRepository(pool), currencyAuthorityManager(t, pool)
	post, err := NewPostRepository(pool).Create(t.Context(), content.PostInput{Title: "Comment waiter", Slug: "comment-waiter"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), comment.CreateInput{PostID: post.ID, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "Retained", Status: comment.StatusApproved})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.AuthenticateContext(t.Context(), "row-wait", "currency-user-0", "Isolated currency integration password")
	if err != nil {
		t.Fatal(err)
	}
	before := commentAuthorityPGState(t, pool)
	holder, err := base.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(context.Background())
	if _, err = holder.Exec(t.Context(), `SELECT id FROM np_comments WHERE id=$1 FOR UPDATE`, c.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	ctx = comment.WithWriteAuthorization(ctx, func(bound context.Context) error { _, err := manager.ResolveSession(bound, token); return err })
	done := make(chan error, 1)
	go func() {
		_, err := store.ChangeStatus(ctx, c.ID, comment.Mutation{ExpectedVersion: c.Version, Actor: "moderator"}, comment.StatusSpam)
		done <- err
	}()
	deadline, ticker := time.NewTimer(5*time.Second), time.NewTicker(10*time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for {
		var blocked bool
		if err := base.pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, application).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatal("mutation did not wait for row lock", err)
		case <-deadline.C:
			t.Fatal("row lock wait was not observed")
		case <-ticker.C:
		}
	}
	if err := currencyAuthorityManager(t, base.pool).RevokeSessionContext(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if err := holder.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
	case <-ctx.Done():
		t.Fatal("mutation did not finish after row unlock")
	}
	if !errors.Is(err, auth.ErrSessionNotFound) || !reflect.DeepEqual(before, commentAuthorityPGState(t, pool)) {
		t.Fatal("revoked row waiter committed", err)
	}
}
