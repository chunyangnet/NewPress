package httpserver

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/media"
	"newpress.local/newpress/internal/mediausage"
)

func TestMediaReadAuthorityBoundaries(t *testing.T) {
	paths := map[string]string{
		"list": "/api/v1/admin/media", "item": "/api/v1/admin/media/1",
		"references": "/api/v1/admin/media/1/references",
		"library":    "/admin/media/", "edit": "/admin/media/1/edit/",
	}
	for _, boundary := range []string{"resolved", "scan", "scan-error", "scan-budget", "render", "headers"} {
		for _, endpoint := range []string{"list", "item", "references", "library", "edit"} {
			if strings.HasPrefix(boundary, "scan") && endpoint != "references" && endpoint != "edit" || boundary == "render" && endpoint != "library" && endpoint != "edit" {
				continue
			}
			for _, change := range []string{"logout", "logout-with-fallback", "suspension", "permission", "content-scope", "role-capabilities", "cancel", "outage", "allowed"} {
				t.Run(boundary+"/"+endpoint+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, users, sessions, fallback, owner := newProfileCommitServer(t)
					user, cookie, _ := createAndLoginTestUser(t, manager, owner, "media-reader", "media-reader@example.test", "Media reader", "administrator")
					_, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 8, 6)), media.UploadInput{Filename: "private.png", Title: "PRIVATE-MEDIA-READ"}, 8192)
					if err != nil {
						t.Fatal(err)
					}
					before := s.media.Snapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					reached := false
					after := func() {
						reached = true
						switch change {
						case "cancel":
							cancel()
						case "outage":
							sessions.getErr = errors.New("PRIVATE-SESSION-FAULT")
						case "role-capabilities":
							if err := users.EnsureRoles(t.Context(), []auth.Role{{Slug: "administrator", Name: "管理员", BuiltIn: true, Capabilities: []string{auth.CapabilityAdminAccess, auth.CapabilityMediaRead, auth.CapabilityMediaWrite}}}); err != nil {
								t.Error(err)
							}
						case "content-scope":
							// Authors retain media.read but lose access to other authors
							// and settings references. Checking media.read alone is unsafe.
							_, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: user.Status, RoleSlugs: []string{"author"}})
							if err != nil {
								t.Error(err)
							}
						default:
							autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
						}
					}
					s.mediaUsage.SetFeatures(func(context.Context, media.Item) ([]mediausage.Reference, error) {
						if strings.HasPrefix(boundary, "scan") {
							runAutosaveBoundary(&after)
						}
						if boundary == "scan-error" {
							return nil, errors.New("PRIVATE-SCAN-FAULT")
						}
						if boundary == "scan-budget" {
							return nil, context.DeadlineExceeded
						}
						return []mediausage.Reference{{Source: mediausage.SourceLink, Title: "PRIVATE-REFERENCE-READ"}}, nil
					})
					if boundary == "render" {
						s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: after}
					}
					if boundary == "resolved" {
						sessions.touches = 0
						sessions.afterTouch = func(count int) {
							if count == 1 {
								sessions.afterTouch = nil
								runAutosaveBoundary(&after)
							}
						}
					}
					r := httptest.NewRequest(http.MethodGet, "https://example.test"+paths[endpoint], nil).WithContext(ctx)
					r.AddCookie(cookie)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					w := httptest.NewRecorder()
					var writer http.ResponseWriter = w
					if boundary == "headers" {
						writer = &mediaWorkHeaderWriter{ResponseWriter: w, after: after}
					}
					aborted := serveAIGenerationBoundary(handler, writer, r)
					if !reached || !reflect.DeepEqual(before, s.media.Snapshot()) {
						t.Fatal("read boundary missing or library changed", reached, w.Code)
					}
					if change != "allowed" && (boundary == "headers" || change == "cancel") {
						if !aborted || w.Body.Len() != 0 {
							t.Fatal("revoked read completed", aborted, w.Code, w.Body.Len())
						}
						return
					}
					want := map[string]int{"logout": 401, "logout-with-fallback": 401, "suspension": 401, "permission": 403, "content-scope": 403, "role-capabilities": 403, "outage": 503, "allowed": 200}[change]
					if change == "allowed" && (boundary == "scan-error" || boundary == "scan-budget") && endpoint == "references" {
						want = 503
					}
					if aborted || w.Code != want || change != "allowed" && strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Fatal("read used stale authority", aborted, w.Code, want)
					}
					if change == "allowed" && want == 200 && !strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Error("allowed read lost its data")
					}
					if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
						t.Error("private response is cacheable")
					}
					if change != "allowed" && w.Header().Get("ETag") != "" {
						t.Error("denied response retained the item ETag")
					}
					if change == "outage" && (w.Header().Get("Retry-After") != "5" || w.Header().Get("Set-Cookie") != "") {
						t.Error("session outage policy changed")
					}
				})
			}
		}
	}
}

func TestMediaReadWaitsForStorage(t *testing.T) {
	for _, path := range []string{"/api/v1/admin/media", "/api/v1/admin/media/1", "/api/v1/admin/media/1/references", "/admin/media/", "/admin/media/1/edit/"} {
		for _, change := range []string{"logout", "cancel", "allowed"} {
			t.Run(path+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, sessions, cookie, _ := newProfileCommitServer(t)
				payload := httpTestPNG(t, 8, 6)
				input := media.UploadInput{Filename: "held.png", Title: "PRIVATE-HELD-READ"}
				if _, err := s.media.Upload(t.Context(), bytes.NewReader(payload), input, 8192); err != nil {
					t.Fatal(err)
				}
				before := s.media.Snapshot()
				locked, release, uploadDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
				checks := 0
				ctx := media.WithWriteAccess(t.Context(), func(context.Context) error {
					checks++
					if checks == 2 {
						close(locked)
						<-release
					}
					return nil
				})
				go func() { _, err := s.media.Upload(ctx, bytes.NewReader(payload), input, 8192); uploadDone <- err }()
				released := false
				defer func() {
					if !released {
						close(release)
					}
					<-uploadDone
				}()
				select {
				case <-locked:
				case <-time.After(3 * time.Second):
					t.Fatal("upload lock was not reached")
				}
				requestCtx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+path, nil).WithContext(requestCtx)
				r.AddCookie(cookie)
				resolved := make(chan struct{})
				sessions.afterTouch = func(int) { sessions.afterTouch = nil; close(resolved) }
				type result struct {
					w       *httptest.ResponseRecorder
					aborted bool
				}
				done := make(chan result, 1)
				go func() { w, a := commentAuthorityServe(handler, r); done <- result{w, a} }()
				select {
				case <-resolved:
				case <-time.After(3 * time.Second):
					t.Fatal("request identity was not resolved")
				}
				select {
				case <-done:
					t.Fatal("read crossed held storage lock")
				case <-time.After(30 * time.Millisecond):
				}
				if change == "logout" {
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				}
				if change == "cancel" {
					cancel()
				} else {
					close(release)
					released = true
				}
				var got result
				select {
				case got = <-done:
				case <-time.After(750 * time.Millisecond):
					t.Fatal("cancelled read did not leave storage wait")
				}
				if !released {
					close(release)
					released = true
				}
				if change == "cancel" {
					if !got.aborted || got.w.Body.Len() != 0 {
						t.Error("cancelled read returned a response")
					}
				} else {
					want := 401
					if change == "allowed" {
						want = 200
					}
					if got.aborted || got.w.Code != want || change == "logout" && strings.Contains(got.w.Body.String(), "PRIVATE-") {
						t.Error("read used stale storage authority", got.aborted, got.w.Code, want)
					}
				}
				if !reflect.DeepEqual(before, s.media.Snapshot()) {
					t.Error("read or duplicate mutated storage")
				}
			})
		}
	}
}

func TestMediaReadPostErrorRejectsChangedReferenceScope(t *testing.T) {
	for _, boundary := range []string{"scan", "render", "headers"} {
		for _, change := range []bool{false, true} {
			name := "allowed"
			if change {
				name = "role-capabilities"
			}
			t.Run(boundary+"/"+name, func(t *testing.T) {
				t.Parallel()
				s, handler, _, users, _, cookie, actor := newProfileCommitServer(t)
				_, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 8, 6)), media.UploadInput{Filename: "private.png", Title: "PRIVATE-POST-READ"}, 8192)
				if err != nil {
					t.Fatal(err)
				}
				reached := false
				after := func() {
					reached = true
					if change {
						if err := users.EnsureRoles(t.Context(), []auth.Role{{Slug: "administrator", Name: "管理员", BuiltIn: true, Capabilities: []string{auth.CapabilityAdminAccess, auth.CapabilityMediaRead, auth.CapabilityMediaWrite}}}); err != nil {
							t.Error(err)
						}
					}
				}
				s.mediaUsage.SetFeatures(func(context.Context, media.Item) ([]mediausage.Reference, error) {
					if boundary == "scan" {
						runAutosaveBoundary(&after)
					}
					return []mediausage.Reference{{Source: mediausage.SourceLink, Title: "PRIVATE-POST-REFERENCE"}}, nil
				})
				if boundary == "render" {
					s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: after}
				}
				r := authenticatedMediaFormRequest("https://example.test/admin/media/1/edit/", url.Values{"csrf_token": {actor.CSRFToken}, "version": {"1"}, "action": {"save"}, "title": {strings.Repeat("x", 1000)}, "alt_text": {""}, "caption": {""}}, cookie.Value)
				w := httptest.NewRecorder()
				var writer http.ResponseWriter = w
				if boundary == "headers" {
					writer = &mediaWorkHeaderWriter{ResponseWriter: w, after: after}
				}
				aborted := serveAIGenerationBoundary(handler, writer, r)
				if !reached {
					t.Fatal("error projection boundary not reached", w.Code)
				}
				if change && boundary == "headers" {
					if !aborted || w.Body.Len() != 0 {
						t.Error("revoked error page completed")
					}
					return
				}
				want := 422
				if change {
					want = 403
				}
				if aborted || w.Code != want || change && strings.Contains(w.Body.String(), "PRIVATE-") {
					t.Error("stale error projection", aborted, w.Code, want)
				}
			})
		}
	}
}

func TestMediaReadLoopbackSetupCompatibility(t *testing.T) {
	s, _, _, _, _ := newMediaHTTPTestServer(t, 8192)
	manager, err := auth.New(auth.Config{})
	if err != nil {
		t.Fatal(err)
	}
	s.auth = manager
	if _, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 8, 6)), media.UploadInput{Filename: "setup.png", Title: "SETUP-MEDIA-READ"}, 8192); err != nil {
		t.Fatal(err)
	}
	handler := s.routes()
	for name, path := range map[string]string{"list": "/api/v1/admin/media", "item": "/api/v1/admin/media/1", "references": "/api/v1/admin/media/1/references", "library": "/admin/media/", "edit": "/admin/media/1/edit/"} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
			r.RemoteAddr = "127.0.0.1:2345"
			w, aborted := commentAuthorityServe(handler, r)
			if aborted || w.Code != 200 {
				t.Fatal("loopback setup view failed", aborted, w.Code)
			}
			if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Error("setup view is cacheable")
			}
			if strings.Contains(w.Body.String(), `"can_upload":true`) || strings.Contains(w.Body.String(), `"can_trash":true`) || strings.Contains(w.Body.String(), `"can_delete":true`) {
				t.Error("setup view exposed write capability")
			}
		})
	}
}
