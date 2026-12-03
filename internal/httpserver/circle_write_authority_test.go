package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/community"
)

type delayedCircleWriteStore struct {
	community.Store
	before func()
	calls  int
}

func TestCircleWriteFailureBeforeCommit(t *testing.T) {
	for _, upload := range []bool{false, true} {
		for _, outcome := range []string{"unavailable", "cancel"} {
			name := "topic/"
			if upload {
				name = "upload/"
			}
			t.Run(name+outcome, func(t *testing.T) {
				t.Parallel()
				s, _, _, _, _, _ := newPersistentAdminTestServer(t)
				users, err := auth.NewFileUserStore("")
				if err != nil {
					t.Fatal(err)
				}
				sessions := &circleAttachmentFailingSessions{SessionStore: auth.NewMemorySessionStore()}
				const password = "Circle unavailable owner password 2026"
				hash, err := auth.HashPassword(password)
				if err != nil {
					t.Fatal(err)
				}
				manager, err := auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: hash, Users: users, Sessions: sessions, BootstrapEmail: "owner@example.test"})
				if err != nil {
					t.Fatal(err)
				}
				token, owner, err := manager.AuthenticateContext(t.Context(), "circle-outage", "owner", password)
				if err != nil {
					t.Fatal(err)
				}
				s.auth = manager
				base := attachmentAuthorityCircle(t, s, owner)
				before, err := base.Get(t.Context(), "authority")
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				wrapper := &delayedCircleWriteStore{Store: base, before: func() {
					if outcome == "cancel" {
						cancel()
					} else {
						sessions.unavailable.Store(true)
					}
				}}
				s.SetCommunityStore(wrapper)
				objects := filepath.Join(t.TempDir(), "objects")
				files, err := community.NewFiles(objects)
				if err != nil {
					t.Fatal(err)
				}
				s.SetCommunityFiles(files)
				cookie := &http.Cookie{Name: auth.CookieName, Value: token}
				cmd := community.Command{Action: "topic", Key: "circle-outage-topic", Version: before.Version, Title: "Private topic", Body: "Body", Kind: "discussion"}
				payload, _ := json.Marshal(cmd)
				r := httptest.NewRequest(http.MethodPost, attachmentAuthorityBase, bytes.NewReader(payload))
				r.AddCookie(cookie)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("X-CSRF-Token", owner.CSRFToken)
				if upload {
					r = attachmentAuthorityUpload(t, cookie, owner, before.Version, "circle-outage-upload")
				}
				r = r.WithContext(ctx)
				w, aborted := commentAuthorityServe(s.routes(), r)
				after, err := base.Get(t.Context(), "authority")
				if err != nil || before.Version != after.Version || wrapper.calls != 1 {
					t.Fatal("failed check committed or did not reach storage", err, wrapper.calls)
				}
				if outcome == "cancel" {
					if !aborted {
						t.Fatal("cancelled request was not aborted", w.Code)
					}
				} else if aborted || w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "private attachment session") {
					t.Fatal("session outage response leaked details or revoked cookie", aborted, w.Code, w.Body.String())
				}
				if upload {
					entries, err := os.ReadDir(objects)
					want := 0
					if outcome == "cancel" {
						want = 1 // Generic cancellation remains an uncertain commit.
					}
					if err != nil || len(entries) != want {
						t.Fatal("incorrect cleanup after failed check", len(entries), want, err)
					}
				}
			})
		}
	}
}

func (s *delayedCircleWriteStore) Apply(ctx context.Context, slug string, actor community.Actor, cmd community.Command, now time.Time) (community.Result, error) {
	s.calls++
	runAutosaveBoundary(&s.before)
	return s.Store.Apply(ctx, slug, actor, cmd, now)
}

func TestCircleDelayedWriteAuthority(t *testing.T) {
	for _, boundary := range []string{"body", "store", "upload-store"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "module", "allowed", "downgraded-member"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
				user, cookie, principal := createAndLoginTestUser(t, manager, owner, "circle-writer", "circle-writer@example.test", "Circle writer", "administrator")
				path := filepath.Join(t.TempDir(), "community.json")
				base, err := community.NewFileStore(path)
				if err != nil {
					t.Fatal(err)
				}
				s.config.CommunityEnabled = true
				s.SetCommunityStore(base)
				attachmentAuthorityApply(t, base, community.Actor{ID: owner.UserID, Admin: true}, community.Command{Action: "create", Name: "Authority", OwnerID: owner.UserID, Visibility: "members", JoinPolicy: "open"})
				if change == "downgraded-member" {
					attachmentAuthorityApply(t, base, community.Actor{ID: user.ID}, community.Command{Action: "join"})
				}
				circle, err := base.Get(t.Context(), "authority")
				if err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				objects := filepath.Join(t.TempDir(), "objects")
				files, err := community.NewFiles(objects)
				if err != nil {
					t.Fatal(err)
				}
				s.SetCommunityFiles(files)
				changed := false
				revoke := func() {
					changed = true
					if change == "module" {
						accountAuthorityModule(t, s, "community", false)
					} else {
						value := change
						if change == "downgraded-member" {
							value = "permission"
						}
						autosaveAuthorityRevoke(t, manager, owner, user, cookie, value)
					}
				}
				cmd := community.Command{Action: "topic", Key: "circle-delayed-topic", Version: circle.Version, Title: "PRIVATE-DELAYED-TOPIC", Body: "New body", Kind: "discussion"}
				payload, err := json.Marshal(cmd)
				if err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest(http.MethodPost, attachmentAuthorityBase, bytes.NewReader(payload))
				r.AddCookie(cookie)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("X-CSRF-Token", principal.CSRFToken)
				if boundary == "upload-store" {
					r = attachmentAuthorityUpload(t, cookie, principal, circle.Version, "circle-delayed-upload")
				}
				if change == "logout-with-fallback" {
					r.AddCookie(fallback)
				}
				if boundary == "body" {
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: revoke}
				} else {
					s.SetCommunityStore(&delayedCircleWriteStore{Store: base, before: revoke})
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if !changed {
					t.Fatal("authority boundary was not reached", w.Code, w.Body.String())
				}
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if change == "allowed" || change == "downgraded-member" {
					if w.Code != http.StatusOK || bytes.Equal(before, after) {
						t.Fatal("authorized write rejected", w.Code, w.Body.String())
					}
					return
				}
				if !bytes.Equal(before, after) {
					t.Error("revoked request changed circle metadata, receipts or activity")
				}
				want := http.StatusUnauthorized
				if change == "permission" {
					want = http.StatusForbidden
				} else if change == "module" {
					want = http.StatusNotFound
				}
				if w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-DELAYED") {
					t.Error("revoked request response", w.Code, want, w.Body.String())
				}
				if boundary == "upload-store" {
					// Definite access rejection must also collect the staged object.
					entries, err := os.ReadDir(objects)
					if err != nil || len(entries) != 0 {
						t.Error("definite rejection retained staged upload", len(entries), err)
					}
				}
			})
		}
	}
}
