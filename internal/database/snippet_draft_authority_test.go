package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/contenthtml"
)

type snippetDraftAuthorityTx struct {
	pgx.Tx
	reads                      int
	sourceAuthor, resultAuthor int64
}
type snippetDraftAuthorityRow struct{ id, author int64 }

func (row snippetDraftAuthorityRow) Scan(dst ...any) error {
	*dst[0].(*int64) = row.id
	*dst[1].(*int64) = row.author
	return nil
}
func (tx *snippetDraftAuthorityTx) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	tx.reads++
	author := tx.sourceAuthor
	if strings.Contains(query, "FOR SHARE") {
		author = tx.resultAuthor
	}
	return snippetDraftAuthorityRow{id: args[0].(int64), author: author}
}

func TestSnippetDraftTransactionBoundAuthority(t *testing.T) {
	for _, replay := range []bool{false, true} {
		for _, change := range []string{"allowed", "own", "foreign", "revoked", "identity", "cancel", "unavailable"} {
			t.Run(fmt.Sprintf("replay=%v/%s", replay, change), func(t *testing.T) {
				pool, other := &pgxpool.Pool{}, &pgxpool.Pool{}
				r := NewPostRepository(pool)
				tx := &snippetDraftAuthorityTx{sourceAuthor: 17, resultAuthor: 17}
				a := content.SnippetAccess{UserID: 17, Identity: "user:17", Actor: "editor", Read: true, Manage: true}
				request := content.Submission{SnippetDraft: &content.SnippetDraftGuard{Access: a, Request: content.SnippetDraftRequest{PostID: 3}}}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				sentinel := errors.New("session unavailable")
				called := false
				ctx = content.WithSnippetDraftAccess(ctx, func(bound context.Context) (content.SnippetAccess, error) {
					called = true
					child, stop := context.WithTimeout(bound, time.Second)
					defer stop()
					if authorizationQueries(child, pool) != tx || authorizationQueries(child, other) != other {
						t.Fatal("lost transaction binding or crossed pool")
					}
					current := a
					switch change {
					case "own", "foreign":
						current.Manage = false
						current.WriteOwn = true
					case "revoked":
						current.Read = false
					case "identity":
						current.UserID++
					case "cancel":
						cancel()
					case "unavailable":
						return current, sentinel
					}
					return current, nil
				})
				if change == "foreign" {
					tx.sourceAuthor = 99
				}
				err := r.checkSnippetDraftAuthority(ctx, tx, request, content.SubmissionReceipt{PostID: 4}, replay)
				var want error
				switch change {
				case "foreign":
					if !replay {
						want = content.ErrNotFound
					}
				case "revoked", "identity":
					want = content.ErrSnippetPermission
				case "cancel":
					want = context.Canceled
				case "unavailable":
					want = sentinel
				}
				if !called || !errors.Is(err, want) {
					t.Fatal("authority result", called, err, want)
				}
				if want != nil && change != "foreign" && tx.reads != 0 {
					t.Fatal("queried results after denial")
				}
				if authorizationQueries(ctx, pool) != pool {
					t.Fatal("transaction binding escaped")
				}
			})
		}
	}
}

func TestPostgreSQLSnippetDraftSessionAuthorityOneConnection(t *testing.T) {
	ctx, base := openSetupIntegrationPool(t)
	if err := Migrate(ctx, base); err != nil {
		t.Fatal(err)
	}
	config := base.Config().Copy()
	config.MaxConns = 1
	config.MinConns = 0
	application := fmt.Sprintf("snippet_draft_authority_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	users := NewUserRepository(pool)
	if err = users.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Snippet session integration password")
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.CreateUser(ctx, auth.UserMutation{Actor: "test"}, auth.UserInput{Username: "draft-session-editor", DisplayName: "Editor", RoleSlugs: []string{"editor"}, Status: auth.UserStatusActive}, hash)
	if err != nil {
		t.Fatal(err)
	}
	manager := currencyAuthorityManager(t, pool)
	revoker := currencyAuthorityManager(t, base)
	token, principal, err := manager.AuthenticateContext(ctx, "snippet-session", user.Username, "Snippet session integration password")
	if err != nil {
		t.Fatal(err)
	}
	a := content.SnippetAccess{UserID: principal.UserID, Identity: fmt.Sprintf("user:%d", principal.UserID), Actor: principal.Username, Read: true, Manage: true}
	r := NewPostRepository(pool)
	snippet, err := r.SaveSnippet(ctx, 0, content.Mutation{}, content.SnippetInput{Title: "shared", ContentSource: "<p>private draft body</p>", Visibility: content.SnippetShared}, a)
	if err != nil {
		t.Fatal(err)
	}
	post, err := r.Create(ctx, content.PostInput{Title: "source", AuthorID: a.UserID, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: 1})})
	if err != nil {
		t.Fatal(err)
	}
	u := content.SnippetDraftRequest{PostID: post.ID, Version: post.Version}
	plan, err := r.PreviewSnippetDraft(ctx, u, a)
	if err != nil {
		t.Fatal(err)
	}
	guard := func() context.Context {
		return content.WithSnippetDraftAccess(ctx, func(bound context.Context) (content.SnippetAccess, error) {
			p, e := manager.ResolveSession(bound, token)
			if e != nil {
				return content.SnippetAccess{}, e
			}
			return content.SnippetAccess{UserID: p.UserID, Identity: fmt.Sprintf("user:%d", p.UserID), Actor: p.Username, Read: p.Can(auth.CapabilityContentRead), Manage: p.Can(auth.CapabilityContentWrite), WriteOwn: p.Can(auth.CapabilityContentWriteOwn)}, nil
		})
	}
	short, stop := context.WithTimeout(guard(), 5*time.Second)
	err = r.CheckSnippetDraftPreview(short, plan, a)
	stop()
	if err != nil {
		t.Fatal("preview consumed another pool slot or touched read-only transaction", err)
	}
	u.Digest = plan.Digest
	u.RequestKey = strings.Repeat("1", 64)
	request, err := content.NewSnippetDraftSubmission(u, a)
	if err != nil {
		t.Fatal(err)
	}
	// Wait on the source after account locks are held. Logout must still be
	// able to finish, and the eventual commit must observe that revocation.
	holder, err := base.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(context.Background())
	if _, err = holder.Exec(ctx, `SELECT id FROM np_posts WHERE id=$1 FOR UPDATE`, post.ID); err != nil {
		t.Fatal(err)
	}
	waitCtx, waitCancel := context.WithTimeout(guard(), 10*time.Second)
	defer waitCancel()
	done := make(chan error, 1)
	go func() { _, e := r.Submit(waitCtx, request); done <- e }()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		if err = base.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0)`, application).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case e := <-done:
			t.Fatal("source waiter returned early", e)
		case <-deadline.C:
			t.Fatal("source lock wait not observed")
		case <-ticker.C:
		}
	}
	if err = revoker.RevokeSessionContext(ctx, token); err != nil {
		t.Fatal("logout blocked behind pending draft", err)
	}
	if err = holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
	case <-waitCtx.Done():
		t.Fatal("source waiter did not return")
	}
	if !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatal("revoked source waiter committed", err)
	}
	if _, err = r.FindSubmission(ctx, request.Key, request.Fingerprint); !errors.Is(err, content.ErrNotFound) {
		t.Fatal("revoked waiter retained receipt", err)
	}
	token, _, err = manager.AuthenticateContext(ctx, "snippet-session-again", user.Username, "Snippet session integration password")
	if err != nil {
		t.Fatal(err)
	}
	short, stop = context.WithTimeout(guard(), 5*time.Second)
	result, err := r.Submit(short, request)
	stop()
	if err != nil {
		t.Fatal("guard did not share transaction", err)
	}
	short, stop = context.WithTimeout(guard(), 5*time.Second)
	err = r.CheckSnippetDraftReceipt(short, result.Receipt.PostID, a)
	stop()
	if err != nil {
		t.Fatal("receipt metadata used another pool slot", err)
	}
	// A completed request remains replayable after its source is withdrawn.
	if _, err = r.WithdrawSnippet(ctx, snippet.ID, content.Mutation{ExpectedVersion: snippet.Version}, a); err != nil {
		t.Fatal(err)
	}
	short, stop = context.WithTimeout(guard(), 5*time.Second)
	replay, err := r.Submit(short, request)
	stop()
	if err != nil || !replay.Replayed || replay.Receipt.PostID != result.Receipt.PostID {
		t.Fatal("valid replay", replay, err)
	}
	if err = manager.RevokeSessionContext(ctx, token); err != nil {
		t.Fatal(err)
	}
	short, stop = context.WithTimeout(guard(), 5*time.Second)
	_, err = r.Submit(short, request)
	stop()
	if !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatal("revoked replay", err)
	}
	if err = r.CheckSnippetDraftReceipt(guard(), result.Receipt.PostID, a); !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatal("revoked receipt metadata", err)
	}
	if err = r.CheckSnippetDraftPreview(guard(), plan, a); err == nil {
		t.Fatal("revoked preview succeeded")
	}
	// A denial after staging the post must roll back both object and receipt.
	snippet, err = r.SaveSnippet(ctx, snippet.ID, content.Mutation{ExpectedVersion: snippet.Version + 1}, content.SnippetInput{Title: "reshared", ContentSource: "<p>new generation</p>", Visibility: content.SnippetShared}, a)
	if err != nil {
		t.Fatal(err)
	}
	post, err = r.Update(ctx, post.ID, content.Mutation{ExpectedVersion: post.Version}, content.PostInput{Title: "new source", AuthorID: a.UserID, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: snippet.ID, Version: snippet.CurrentVersion})})
	if err != nil {
		t.Fatal(err)
	}
	u = content.SnippetDraftRequest{PostID: post.ID, Version: post.Version}
	plan, err = r.PreviewSnippetDraft(ctx, u, a)
	if err != nil {
		t.Fatal(err)
	}
	u.Digest = plan.Digest
	u.RequestKey = strings.Repeat("2", 64)
	request, err = content.NewSnippetDraftSubmission(u, a)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("late session denial")
	seen := false
	deny := content.WithSnippetDraftAccess(ctx, func(bound context.Context) (content.SnippetAccess, error) {
		var staged int
		if e := authorizationQueries(bound, pool).QueryRow(bound, `SELECT count(*) FROM np_content_submissions WHERE key_hash=$1`, request.Key).Scan(&staged); e != nil {
			return a, e
		}
		seen = staged == 1
		return a, sentinel
	})
	short, stop = context.WithTimeout(deny, 5*time.Second)
	_, err = r.Submit(short, request)
	stop()
	if !seen || !errors.Is(err, sentinel) {
		t.Fatal("late staged guard", seen, err)
	}
	if _, err = r.FindSubmission(ctx, request.Key, request.Fingerprint); !errors.Is(err, content.ErrNotFound) {
		t.Fatal("partial receipt", err)
	}
	list, err := r.ListAdmin(ctx, content.AdminQuery{Limit: 10})
	if err != nil || list.Total != 2 {
		t.Fatal("partial draft", list.Total, err)
	}
}
