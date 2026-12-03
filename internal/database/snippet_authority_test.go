package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/contenthtml"
)

func TestPostgreSQLSnippetSessionAuthority(t *testing.T) {
	ctx, base := openSetupIntegrationPool(t)
	if err := Migrate(ctx, base); err != nil {
		t.Fatal(err)
	}
	config := base.Config().Copy()
	config.MaxConns, config.MinConns = 1, 0
	application := fmt.Sprintf("snippet_authority_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	users := NewUserRepository(pool)
	if err := users.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Snippet authority integration password")
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.CreateUser(ctx, auth.UserMutation{Actor: "test"}, auth.UserInput{Username: "snippet-authority-editor", DisplayName: "Editor", RoleSlugs: []string{"editor"}, Status: auth.UserStatusActive}, hash)
	if err != nil {
		t.Fatal(err)
	}
	manager := currencyAuthorityManager(t, pool)
	revoker := currencyAuthorityManager(t, base)
	r := NewPostRepository(pool)
	a := content.SnippetAccess{UserID: user.ID, Identity: fmt.Sprintf("user:%d", user.ID), Actor: user.Username, Read: true, Manage: true}
	for index, op := range []string{"create", "save", "withdraw", "withdraw-replay", "apply", "replay"} {
		t.Run(op, func(t *testing.T) {
			token, _, err := manager.AuthenticateContext(ctx, "snippet-session-"+op, user.Username, "Snippet authority integration password")
			if err != nil {
				t.Fatal(err)
			}
			guard := content.WithSnippetAccess(ctx, func(bound context.Context) (content.SnippetAccess, error) {
				p, err := manager.ResolveSession(bound, token)
				if err != nil {
					return content.SnippetAccess{}, err
				}
				return content.SnippetAccess{UserID: p.UserID, Identity: fmt.Sprintf("user:%d", p.UserID), Actor: p.Username, Read: p.Can(auth.CapabilityContentRead), Manage: p.Can(auth.CapabilityContentWrite), WriteOwn: p.Can(auth.CapabilityContentWriteOwn)}, nil
			})
			s, err := r.SaveSnippet(ctx, 0, content.Mutation{}, content.SnippetInput{Title: "shared " + op, ContentSource: "<p>first</p>", Visibility: content.SnippetShared}, a)
			if err != nil {
				t.Fatal(err)
			}
			post, err := r.Create(ctx, content.PostInput{Title: "source " + op, AuthorID: a.UserID, ContentSource: contenthtml.SnippetShell(contenthtml.SnippetKey{ID: s.ID, Version: s.CurrentVersion})})
			if err != nil {
				t.Fatal(err)
			}
			s, err = r.SaveSnippet(ctx, s.ID, content.Mutation{ExpectedVersion: s.Version}, content.SnippetInput{Title: s.Title, ContentSource: "<p>second</p>", Visibility: content.SnippetShared}, a)
			if err != nil {
				t.Fatal(err)
			}
			u := content.SnippetUpdate{SnippetID: s.ID, SnippetVersion: s.Version, Items: []content.SnippetSelection{{ID: post.ID, Version: post.Version}}}
			plan, err := r.PreviewSnippetUpdate(ctx, u, a)
			if err != nil {
				t.Fatal(err)
			}
			u.Digest, u.RequestKey = plan.Digest, strings.Repeat(fmt.Sprint(index+1), 64)
			if op == "replay" {
				if _, err = r.ApplySnippetUpdate(ctx, u, a); err != nil {
					t.Fatal(err)
				}
			}
			if op == "withdraw-replay" {
				s, err = r.WithdrawSnippet(ctx, s.ID, content.Mutation{ExpectedVersion: s.Version}, a)
				if err != nil {
					t.Fatal(err)
				}
			}
			beforeList, err := r.ListSnippets(ctx, a, 100, 0)
			if err != nil {
				t.Fatal(err)
			}
			run := func(runCtx context.Context) error {
				switch op {
				case "create":
					_, err := r.SaveSnippet(runCtx, 0, content.Mutation{}, content.SnippetInput{Title: "new", ContentSource: "<p>new</p>", Visibility: content.SnippetShared}, a)
					return err
				case "save":
					_, err := r.SaveSnippet(runCtx, s.ID, content.Mutation{ExpectedVersion: s.Version}, content.SnippetInput{Title: "updated", ContentSource: "<p>updated</p>", Visibility: content.SnippetShared}, a)
					return err
				case "withdraw", "withdraw-replay":
					_, err := r.WithdrawSnippet(runCtx, s.ID, content.Mutation{ExpectedVersion: s.Version}, a)
					return err
				default:
					_, err := r.ApplySnippetUpdate(runCtx, u, a)
					return err
				}
			}
			short, stop := context.WithTimeout(guard, 5*time.Second)
			err = r.CheckSnippetRead(short, content.SnippetReadGuard{Snippets: []content.Snippet{s}, Manage: true}, a)
			stop()
			if err != nil {
				t.Fatal("metadata nested pool acquisition or read-only session touch", err)
			}
			holder, err := base.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(context.Background())
			switch op {
			case "apply":
				_, err = holder.Exec(ctx, `SELECT id FROM np_posts WHERE id=$1 FOR UPDATE`, post.ID)
			case "save", "withdraw", "withdraw-replay":
				_, err = holder.Exec(ctx, `SELECT id FROM np_snippets WHERE id=$1 FOR UPDATE`, s.ID)
			default:
				_, err = holder.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, snippetWriteLock)
			}
			if err != nil {
				t.Fatal(err)
			}
			waiting, cancel := context.WithTimeout(guard, 10*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- run(waiting) }()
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
				case err = <-done:
					t.Fatal("waiter returned early", err)
				case <-deadline.C:
					t.Fatal("lock wait not observed")
				case <-ticker.C:
				}
			}
			if err = revoker.RevokeSessionContext(ctx, token); err != nil {
				t.Fatal("logout blocked", err)
			}
			if err = holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			err = <-done
			if !errors.Is(err, auth.ErrSessionNotFound) {
				t.Error("revoked waiter committed", err)
			}
			got, err := r.GetSnippet(ctx, s.ID, a)
			if err != nil || got.Version != s.Version {
				t.Error("partial snippet", got.Version, s.Version, err)
			}
			list, err := r.ListSnippets(ctx, a, 100, 0)
			if err != nil || list.Total != beforeList.Total {
				t.Error("partial create", list.Total, beforeList.Total, err)
			}
			current, err := r.GetByID(ctx, post.ID)
			want := post.Version
			if op == "replay" {
				want++
			}
			if err != nil || current.Version != want {
				t.Error("partial post", current.Version, want, err)
			}
			var receiptCount int
			if err = base.QueryRow(ctx, `SELECT count(*) FROM np_snippet_receipts WHERE identity=$1 AND request_key=$2`, a.Identity, u.RequestKey).Scan(&receiptCount); err != nil {
				t.Fatal(err)
			}
			wantReceipts := 0
			if op == "replay" {
				wantReceipts = 1
			}
			if receiptCount != wantReceipts {
				t.Error("partial receipt", receiptCount)
			}
			if t.Failed() {
				return
			}
			token, _, err = manager.AuthenticateContext(ctx, "snippet-retry-"+op, user.Username, "Snippet authority integration password")
			if err != nil {
				t.Fatal(err)
			}
			short, stop = context.WithTimeout(guard, 5*time.Second)
			err = run(short)
			stop()
			if err != nil {
				t.Fatal("authorized transaction could not complete with one connection", err)
			}
			if op == "apply" {
				if _, err = r.WithdrawSnippet(ctx, s.ID, content.Mutation{ExpectedVersion: s.Version}, a); err != nil {
					t.Fatal(err)
				}
				if _, err = users.UpdateUser(ctx, user.ID, auth.UserMutation{ExpectedVersion: user.Version, Actor: "test"}, auth.UserInput{Username: user.Username, DisplayName: user.DisplayName, Status: user.Status, RoleSlugs: []string{"author"}}); err != nil {
					t.Fatal(err)
				}
				short, stop = context.WithTimeout(guard, 5*time.Second)
				result, err := r.ApplySnippetUpdate(short, u, a)
				stop()
				if err != nil || !result.Replayed {
					t.Fatal("receipt lost after withdrawal or capability narrowing", result.Replayed, err)
				}
				user, err = users.UpdateUser(ctx, user.ID, auth.UserMutation{ExpectedVersion: user.Version + 1, Actor: "test"}, auth.UserInput{Username: user.Username, DisplayName: user.DisplayName, Status: user.Status, RoleSlugs: []string{"editor"}})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSnippetTransactionBoundAuthority(t *testing.T) {
	for _, manage := range []bool{false, true} {
		for _, change := range []string{"allowed", "own", "identity", "revoked", "cancel", "unavailable"} {
			t.Run(fmt.Sprintf("manage=%v/%s", manage, change), func(t *testing.T) {
				pool, other := &pgxpool.Pool{}, &pgxpool.Pool{}
				tx := &snippetDraftAuthorityTx{}
				r := NewPostRepository(pool)
				a := content.SnippetAccess{UserID: 17, Identity: "user:17", Actor: "editor", Read: true, Manage: true}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				sentinel := errors.New("authority unavailable")
				called := false
				ctx = content.WithSnippetAccess(ctx, func(bound context.Context) (content.SnippetAccess, error) {
					called = true
					if authorizationQueries(bound, pool) != tx || authorizationQueries(bound, other) != other {
						t.Fatal("incorrect transaction binding")
					}
					current := a
					switch change {
					case "own":
						current.Manage, current.WriteOwn = false, true
					case "identity":
						current.UserID++
					case "revoked":
						current.Read = false
					case "cancel":
						cancel()
					case "unavailable":
						return current, sentinel
					}
					return current, nil
				})
				_, err := r.resolveSnippetAuthority(ctx, tx, a, manage)
				var want error
				switch change {
				case "own":
					if manage {
						want = content.ErrSnippetPermission
					}
				case "identity", "revoked":
					want = content.ErrSnippetPermission
				case "cancel":
					want = context.Canceled
				case "unavailable":
					want = sentinel
				}
				if !called || !errors.Is(err, want) {
					t.Fatal(called, err, want)
				}
				if authorizationQueries(ctx, pool) != pool {
					t.Fatal("binding escaped")
				}
			})
		}
	}
}
