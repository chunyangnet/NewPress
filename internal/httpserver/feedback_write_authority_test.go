package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/feedback"
)

type delayedFeedbackWriteStore struct {
	feedback.Store
	before       func()
	beforeCommit func()
	afterGet     func()
	calls        int
}

func (s *delayedFeedbackWriteStore) Apply(ctx context.Context, slug string, actor feedback.Actor, cmd feedback.Command, now time.Time) (feedback.Result, error) {
	s.calls++
	runAutosaveBoundary(&s.before)
	if s.beforeCommit != nil {
		parent := ctx
		checks := 0
		ctx = feedback.WithWriteActor(ctx, func(context.Context) (feedback.Actor, error) {
			checks++
			if checks == 2 {
				runAutosaveBoundary(&s.beforeCommit)
			}
			return feedback.ResolveWriteActor(parent, actor)
		})
	}
	return s.Store.Apply(ctx, slug, actor, cmd, now)
}

func (s *delayedFeedbackWriteStore) Get(ctx context.Context, slug string) (feedback.Board, error) {
	b, err := s.Store.Get(ctx, slug)
	runAutosaveBoundary(&s.afterGet)
	return b, err
}

func TestFeedbackDelayedWriteAuthority(t *testing.T) {
	for _, operation := range []string{"configure", "submit"} {
		for _, boundary := range []string{"body", "store"} {
			for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "module", "allowed", "downgraded-subscriber"} {
				if operation == "configure" && change == "downgraded-subscriber" {
					continue
				}
				t.Run(operation+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
					user, cookie, principal := createAndLoginTestUser(t, manager, owner, "feedback-writer", "feedback-writer@example.test", "Feedback writer", "administrator")
					path := filepath.Join(t.TempDir(), "feedback.json")
					base, err := feedback.NewFileStore(path)
					if err != nil {
						t.Fatal(err)
					}
					settings := feedback.Defaults()
					settings.Moderation = true
					if change != "downgraded-subscriber" {
						settings.Permissions = nil
					}
					created, err := base.Apply(t.Context(), "delayed", feedbackActor(owner), feedback.Command{Action: "create", Key: "delayed-feedback-create", Settings: &settings}, time.Now().UTC())
					if err != nil {
						t.Fatal(err)
					}
					before, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					settings.Name = "Changed settings"
					cmd := feedback.Command{Action: "configure", Key: "delayed-feedback-write", Version: created.Version, Settings: &settings}
					if operation == "submit" {
						cmd = feedback.Command{Action: "submit", Key: "delayed-feedback-write", Version: created.Version, Title: "PRIVATE-DELAYED-FEEDBACK", Body: "Private body", Kind: "issue"}
					}
					changed := false
					after := func() {
						changed = true
						if change == "module" {
							accountAuthorityModule(t, s, "feedback", false)
						} else {
							outcome := change
							if outcome == "downgraded-subscriber" {
								outcome = "permission"
							}
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, outcome)
						}
					}
					wrapped := &delayedFeedbackWriteStore{Store: base}
					s.SetFeedbackStore(wrapped)
					payload, _ := json.Marshal(cmd)
					r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/feedback/delayed", bytes.NewReader(payload))
					r.AddCookie(cookie)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					r.Header.Set("Origin", "https://example.test")
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("X-CSRF-Token", principal.CSRFToken)
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
					} else {
						wrapped.before = after
					}
					w, aborted := commentAuthorityServe(handler, r)
					if !changed {
						t.Fatal("write boundary not reached", w.Code)
					}
					current, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if change == "allowed" || change == "downgraded-subscriber" {
						if aborted || w.Code != 200 || bytes.Equal(before, current) {
							t.Fatal("authorized feedback write failed", aborted, w.Code)
						}
						if change == "downgraded-subscriber" {
							b, err := base.Get(t.Context(), "delayed")
							if err != nil || len(b.Items) != 1 || b.Items[0].Visibility != "pending" {
								t.Fatal("downgrade skipped moderation", err, b.Items)
							}
						}
					} else {
						want := http.StatusUnauthorized
						if change == "permission" {
							want = 403
						}
						if change == "module" {
							want = 404
						}
						if !bytes.Equal(before, current) {
							t.Error("revoked request changed settings, content or receipts")
						}
						if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-DELAYED") {
							t.Fatal(fmt.Sprintf("revoked feedback write: aborted=%t status=%d want=%d", aborted, w.Code, want))
						}
					}
				})
			}
		}
	}
}

func TestFeedbackWriteFailureAtBoundary(t *testing.T) {
	for _, boundary := range []string{"body", "store", "commit"} {
		for _, outcome := range []string{"unavailable", "cancel", "csrf", "module", "permission", "logout", "downgrade", "allowed"} {
			t.Run(boundary+"/"+outcome, func(t *testing.T) {
				t.Parallel()
				s, _, manager, _, cookie, owner := newPersistentAdminTestServer(t)
				sessions := &circleAttachmentFailingSessions{SessionStore: auth.NewMemorySessionStore()}
				if outcome == "unavailable" {
					users, err := auth.NewFileUserStore("")
					if err != nil {
						t.Fatal(err)
					}
					const password = "Feedback unavailable owner password 2026"
					hash, err := auth.HashPassword(password)
					if err != nil {
						t.Fatal(err)
					}
					manager, err = auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: hash, Users: users, Sessions: sessions, BootstrapEmail: "owner@example.test"})
					if err != nil {
						t.Fatal(err)
					}
					var token string
					token, owner, err = manager.AuthenticateContext(t.Context(), "feedback-outage", "owner", password)
					if err != nil {
						t.Fatal(err)
					}
					cookie = &http.Cookie{Name: auth.CookieName, Value: token}
					s.auth = manager
				}
				user, writerCookie, principal := createAndLoginTestUser(t, manager, owner, "boundary-writer", "boundary-writer@example.test", "Boundary writer", "administrator")
				cookie = writerCookie
				path := filepath.Join(t.TempDir(), "feedback.json")
				base, err := feedback.NewFileStore(path)
				if err != nil {
					t.Fatal(err)
				}
				settings := feedback.Defaults()
				settings.Moderation = true
				if outcome == "permission" {
					settings.Permissions = nil
				}
				if _, err := base.Apply(t.Context(), "boundary", feedbackActor(owner), feedback.Command{Action: "create", Key: "boundary-feedback-create", Settings: &settings}, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cmd := feedback.Command{Action: "submit", Key: "boundary-feedback-submit", Version: 1, Title: "PRIVATE-BOUNDARY-FEEDBACK", Body: "Feedback body", Kind: "issue"}
				payload, _ := json.Marshal(cmd)
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/feedback/boundary", bytes.NewReader(payload)).WithContext(ctx)
				r.AddCookie(cookie)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("X-CSRF-Token", principal.CSRFToken)
				changed := false
				after := func() {
					changed = true
					switch outcome {
					case "unavailable":
						sessions.unavailable.Store(true)
					case "cancel":
						cancel()
					case "csrf":
						r.Header.Set("X-CSRF-Token", "changed-token")
					case "module":
						accountAuthorityModule(t, s, "feedback", false)
					default:
						change := outcome
						if outcome == "downgrade" {
							change = "permission"
						}
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
					}
				}
				wrapped := &delayedFeedbackWriteStore{Store: base}
				s.SetFeedbackStore(wrapped)
				switch boundary {
				case "body":
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
				case "store":
					wrapped.before = after
				case "commit":
					wrapped.beforeCommit = after
				}
				w, aborted := commentAuthorityServe(s.routes(), r)
				if !changed {
					t.Fatal("boundary not reached", w.Code)
				}
				afterBytes, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if outcome == "allowed" || outcome == "downgrade" && boundary != "commit" {
					if aborted || w.Code != 200 || bytes.Equal(before, afterBytes) {
						t.Fatal("allowed write rejected", aborted, w.Code)
					}
					b, err := base.Get(t.Context(), "boundary")
					if err != nil || len(b.Items) != 1 {
						t.Fatal("missing committed item", err)
					}
					if outcome == "downgrade" && b.Items[0].Visibility != "pending" {
						t.Fatal("moderation bypassed")
					}
					return
				}
				if !bytes.Equal(before, afterBytes) {
					t.Error("rejection changed disk or receipts")
				}
				if outcome == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("cancelled response not aborted", w.Code)
					}
					return
				}
				want := map[string]int{"unavailable": 503, "csrf": 403, "module": 404, "permission": 403, "logout": 401, "downgrade": 409}[outcome]
				if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-BOUNDARY") {
					t.Fatal("wrong rejection response", aborted, w.Code, want)
				}
				if outcome == "unavailable" && (w.Header().Get("Retry-After") != "5" || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "private attachment session")) {
					t.Fatal("session outage leaked details or revoked cookie")
				}
			})
		}
	}
}

func TestFeedbackWriteResponseRechecksAuthority(t *testing.T) {
	for _, action := range []string{"reply", "vote"} {
		for _, change := range []string{"logout", "permission", "module", "allowed"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
				user, cookie, principal := createAndLoginTestUser(t, manager, owner, "response-writer", "response-writer@example.test", "Response writer", "administrator")
				base, err := feedback.NewFileStore("")
				if err != nil {
					t.Fatal(err)
				}
				settings := feedback.Defaults()
				settings.Permissions = nil
				now := time.Now().UTC()
				if _, err = base.Apply(t.Context(), "response", feedbackActor(owner), feedback.Command{Action: "create", Key: "response-create-board", Settings: &settings}, now); err != nil {
					t.Fatal(err)
				}
				first, err := base.Apply(t.Context(), "response", feedbackActor(owner), feedback.Command{Action: "submit", Key: "response-submit-item", Version: 1, Title: "Feedback item", Body: "Feedback body", Kind: "issue"}, now)
				if err != nil {
					t.Fatal(err)
				}
				changed := false
				s.SetFeedbackStore(&delayedFeedbackWriteStore{Store: base, afterGet: func() {
					changed = true
					if change == "module" {
						accountAuthorityModule(t, s, "feedback", false)
					} else {
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
					}
				}})
				cmd := feedback.Command{Action: action, Key: "response-write-command", Version: first.Version, ItemID: first.ItemID}
				if action == "reply" {
					cmd.Body = "Reply body"
				} else {
					yes := true
					cmd.Enabled = &yes
				}
				payload, _ := json.Marshal(cmd)
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/feedback/response", bytes.NewReader(payload))
				r.AddCookie(cookie)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("X-CSRF-Token", principal.CSRFToken)
				w, aborted := commentAuthorityServe(handler, r)
				want := map[string]int{"logout": 401, "permission": 404, "module": 404, "allowed": 200}[change]
				if !changed || aborted || w.Code != want {
					t.Fatal("response authority", changed, aborted, w.Code, want)
				}
				if change != "allowed" && (strings.Contains(w.Body.String(), "reply_page") || strings.Contains(w.Body.String(), "vote_count")) {
					t.Fatal("private response details leaked")
				}
				b, err := base.Get(t.Context(), "response")
				if err != nil || b.Version != first.Version+1 {
					t.Fatal("committed write must remain durable", err, b.Version)
				}
			})
		}
	}
}

func TestFeedbackReplyPageUsesCurrentRole(t *testing.T) {
	for _, downgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("downgrade=%t", downgrade), func(t *testing.T) {
			t.Parallel()
			s, handler, manager, _, _, owner := newPersistentAdminTestServer(t)
			user, cookie, principal := createAndLoginTestUser(t, manager, owner, "page-writer", "page-writer@example.test", "Page writer", "administrator")
			base, err := feedback.NewFileStore("")
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			settings := feedback.Defaults()
			actor := feedbackActor(owner)
			if _, err := base.Apply(t.Context(), "pages", actor, feedback.Command{Action: "create", Key: "pages-create-board", Settings: &settings}, now); err != nil {
				t.Fatal(err)
			}
			seed, err := base.Apply(t.Context(), "pages", actor, feedback.Command{Action: "submit", Key: "pages-submit-item", Version: 1, Title: "Feedback item", Body: "Feedback body", Kind: "issue"}, now)
			if err != nil {
				t.Fatal(err)
			}
			version := seed.Version
			for i := range 30 {
				reply, err := base.Apply(t.Context(), "pages", actor, feedback.Command{Action: "reply", Key: fmt.Sprintf("pages-reply-%08d", i), Version: version, ItemID: seed.ItemID, Body: "Hidden reply"}, now)
				if err != nil {
					t.Fatal(err)
				}
				yes := true
				hidden, err := base.Apply(t.Context(), "pages", actor, feedback.Command{Action: "hide_reply", Key: fmt.Sprintf("pages-hide-%08d", i), Version: reply.Version, ItemID: seed.ItemID, ReplyID: reply.ReplyID, Enabled: &yes}, now)
				if err != nil {
					t.Fatal(err)
				}
				version = hidden.Version
			}
			checked := false
			s.SetFeedbackStore(&delayedFeedbackWriteStore{Store: base, afterGet: func() {
				checked = true
				if downgrade {
					autosaveAuthorityRevoke(t, manager, owner, user, cookie, "permission")
				}
			}})
			cmd := feedback.Command{Action: "reply", Key: "pages-current-role-reply", Version: version, ItemID: seed.ItemID, Body: "Visible reply"}
			payload, _ := json.Marshal(cmd)
			r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/feedback/pages", bytes.NewReader(payload))
			r.AddCookie(cookie)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://example.test")
			r.Header.Set("X-CSRF-Token", principal.CSRFToken)
			w, aborted := commentAuthorityServe(handler, r)
			var result struct {
				ReplyPage int `json:"reply_page"`
			}
			want := 2
			if downgrade {
				want = 1
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !checked || aborted || w.Code != 200 || result.ReplyPage != want {
				t.Fatal("reply page used stale moderation role", result, err, checked, aborted, w.Code, want)
			}
		})
	}
}
