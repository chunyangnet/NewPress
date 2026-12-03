package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/linkpage"
)

func TestLinkPageWriteCancellationAndOutage(t *testing.T) {
	for _, boundary := range []string{"body", "store", "commit"} {
		for _, outcome := range []string{"cancel", "session-outage", "csrf-duplicate"} {
			t.Run(boundary+"/"+outcome, func(t *testing.T) {
				t.Parallel()
				s, _, _, _, cookie, owner := newPersistentAdminTestServer(t)
				var failSession func()
				if outcome == "session-outage" {
					_, _, sessions, c, p := dashboardAuthorityIdentity(t, s, nil)
					cookie, owner = c, p
					fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
					sessions.SessionStore = fault
					failSession = func() { fault.fail.Store(true) }
				}
				base, path, slug, cmd := linkPageWriteFixture(t, owner.UserID, "save_item")
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				payload, _ := json.Marshal(cmd)
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/link-pages/"+slug, bytes.NewReader(payload)).WithContext(ctx)
				r.AddCookie(cookie)
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-CSRF-Token", owner.CSRFToken)
				changed := false
				after := func() {
					changed = true
					switch outcome {
					case "cancel":
						cancel()
					case "session-outage":
						failSession()
					case "csrf-duplicate":
						r.Header.Add("X-CSRF-Token", owner.CSRFToken)
					}
				}
				wrapped := &delayedLinkPageWriteStore{Store: base}
				s.SetLinkPageStore(wrapped)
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
				if err != nil || !bytes.Equal(before, afterBytes) {
					t.Fatal("failed request changed file", err)
				}
				board, err := base.Get(t.Context(), slug)
				if err != nil || board.Version != 1 || len(board.Items) != 0 || len(board.Receipts) != 1 {
					t.Fatal("failed request changed memory", err)
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Error("missing private cache policy")
				}
				if outcome == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("cancelled response completed", aborted, w.Code)
					}
				} else {
					want := 403
					if outcome == "session-outage" {
						want = 503
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Fatal("unsafe failure response", aborted, w.Code, want)
					}
					if outcome == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
						t.Error("outage cleared cookie or omitted retry")
					}
				}
			})
		}
	}
}

type linkPageFailureStore struct {
	linkpage.Store
	err error
}

func (s *linkPageFailureStore) Apply(context.Context, string, linkpage.Actor, linkpage.Command, time.Time) (linkpage.Result, error) {
	return linkpage.Result{}, s.err
}

func TestLinkPageWriteStorageErrors(t *testing.T) {
	for _, outcome := range []string{"unknown", "invalid", "capacity", "conflict", "changed", "not-found", "forbidden", "cancel", "deadline"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
			base, path, slug, cmd := linkPageWriteFixture(t, owner.UserID, "configure")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			fault, want := errors.New("PRIVATE-STORAGE-FAULT C:/secret/links.json"), 503
			switch outcome {
			case "invalid":
				fault, want = linkpage.ErrInvalid, 422
			case "capacity":
				fault, want = linkpage.ErrCapacity, 422
			case "conflict":
				fault, want = linkpage.ErrConflict, 409
			case "changed":
				fault, want = linkpage.ErrChanged, 409
			case "not-found":
				fault, want = linkpage.ErrNotFound, 404
			case "forbidden":
				fault, want = linkpage.ErrForbidden, 403
			case "cancel":
				fault = context.Canceled
			case "deadline":
				fault = context.DeadlineExceeded
			}
			s.SetLinkPageStore(&linkPageFailureStore{Store: base, err: fault})
			payload, _ := json.Marshal(cmd)
			r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/link-pages/"+slug, bytes.NewReader(payload))
			r.AddCookie(cookie)
			r.Header.Set("Origin", "https://example.test")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-CSRF-Token", owner.CSRFToken)
			w, aborted := commentAuthorityServe(handler, r)
			if outcome == "cancel" || outcome == "deadline" {
				if !aborted || w.Body.Len() != 0 {
					t.Fatal("cancelled response completed", aborted, w.Code)
				}
			} else if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") || strings.Contains(w.Body.String(), "secret") {
				t.Fatal("unsafe storage error", aborted, w.Code, want)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed storage changed file", err)
			}
		})
	}
}

func TestLinkPageWriteCapabilityRevocation(t *testing.T) {
	for _, boundary := range []string{"body", "commit"} {
		for _, removed := range []string{auth.CapabilityAdminAccess, auth.CapabilitySettingsManage} {
			t.Run(boundary+"/"+removed, func(t *testing.T) {
				t.Parallel()
				s, _, _, _, _, _ := newPersistentAdminTestServer(t)
				caps := []string{auth.CapabilityAdminAccess, auth.CapabilitySettingsManage}
				_, users, _, cookie, actor := dashboardAuthorityIdentity(t, s, caps)
				base, path, slug, cmd := linkPageWriteFixture(t, actor.UserID, "configure")
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				changed := false
				after := func() {
					changed = true
					var kept []string
					for _, cap := range caps {
						if cap != removed {
							kept = append(kept, cap)
						}
					}
					if err := users.EnsureRoles(t.Context(), []auth.Role{{Slug: "dashboard-role", Name: "Dashboard role", Capabilities: kept}}); err != nil {
						t.Error(err)
					}
				}
				wrapped := &delayedLinkPageWriteStore{Store: base}
				s.SetLinkPageStore(wrapped)
				payload, _ := json.Marshal(cmd)
				r := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/admin/link-pages/"+slug, bytes.NewReader(payload))
				r.AddCookie(cookie)
				r.Header.Set("Origin", "https://example.test")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-CSRF-Token", actor.CSRFToken)
				if boundary == "body" {
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
				} else {
					wrapped.beforeCommit = after
				}
				w, aborted := commentAuthorityServe(s.routes(), r)
				afterBytes, err := os.ReadFile(path)
				if !changed || aborted || w.Code != 403 || err != nil || !bytes.Equal(before, afterBytes) {
					t.Fatal("partial role revocation bypassed", changed, aborted, w.Code, err)
				}
			})
		}
	}
}

func TestLinkPageWriteInvalidURLIsValidation(t *testing.T) {
	for _, raw := range []string{"http://example.com/", "https://127.0.0.1/", "https://example.com:8080/", "https://name:password@example.com/", "https://private.local/"} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
			base, path, slug, cmd := linkPageWriteFixture(t, owner.UserID, "save_item")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			s.SetLinkPageStore(base)
			cmd.Item.URL = raw
			payload, err := json.Marshal(cmd)
			if err != nil {
				t.Fatal(err)
			}
			w := serveContentAPI(handler, cookie, http.MethodPost, "https://example.test/api/v1/admin/link-pages/"+slug, string(payload), authenticatedAPIHeaders(owner))
			if w.Code != 422 || !strings.Contains(w.Body.String(), `"code":"links.invalid"`) || strings.Contains(w.Body.String(), "password") {
				t.Fatal("invalid URL misclassified or exposed", w.Code, w.Body.String())
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("invalid URL changed file", err)
			}
		})
	}
}
