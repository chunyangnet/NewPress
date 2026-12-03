package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/media"
	"newpress.local/newpress/internal/mediausage"
)

func mediaMutationRequest(route, action string, item media.Item, cookie *http.Cookie, actor auth.Principal) *http.Request {
	method, target, body := http.MethodPost, fmt.Sprintf("/api/v1/admin/media/%d/%s", item.ID, action), ""
	if action == "save" {
		method, target, body = http.MethodPatch, fmt.Sprintf("/api/v1/admin/media/%d", item.ID), `{"title":"Changed media"}`
	}
	if action == "delete" {
		method, target = http.MethodDelete, fmt.Sprintf("/api/v1/admin/media/%d", item.ID)
	}
	if route == "form" {
		method, target = http.MethodPost, fmt.Sprintf("/admin/media/%d/edit/", item.ID)
		body = url.Values{"action": {action}, "version": {strconv.FormatInt(item.Version, 10)}, "csrf_token": {actor.CSRFToken}, "title": {"Changed media"}, "alt_text": {item.AltText}, "caption": {item.Caption}}.Encode()
	}
	r := httptest.NewRequest(method, "https://example.test"+target, strings.NewReader(body))
	r.AddCookie(cookie)
	r.Header.Set("Origin", "https://example.test")
	r.Header.Set("X-CSRF-Token", actor.CSRFToken)
	r.Header.Set("If-Match", mediaAPIETag(item))
	if route == "form" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else if action == "save" {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func TestMediaMutationReferenceErrorAuthority(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, fault := range []string{"referenced", "scan-failure"} {
			for _, change := range []string{"logout", "cancel", "session-outage", "allowed"} {
				t.Run(route+"/"+fault+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
					var failSession func()
					if change == "session-outage" {
						m, _, sessions, c, p := dashboardAuthorityIdentity(t, s, nil)
						manager, cookie, owner = m, c, p
						fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
						sessions.SessionStore = fault
						failSession = func() { fault.fail.Store(true) }
					}
					item, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 5, 6)), media.UploadInput{Filename: "private.png", Title: "PRIVATE-MEDIA-TITLE"}, 8192)
					if err != nil {
						t.Fatal(err)
					}
					before := s.media.Snapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					changed := false
					s.mediaUsage.SetFeatures(func(context.Context, media.Item) ([]mediausage.Reference, error) {
						if !changed {
							changed = true
							switch change {
							case "logout":
								if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
									t.Error(err)
								}
							case "cancel":
								cancel()
							case "session-outage":
								failSession()
							}
						}
						if fault == "scan-failure" {
							return nil, errors.New("PRIVATE-SCAN-FAULT")
						}
						return []mediausage.Reference{{Source: mediausage.SourceLink, Title: "PRIVATE-REFERENCE"}}, nil
					})
					r := mediaMutationRequest(route, "trash", item, cookie, owner).WithContext(ctx)
					w, aborted := commentAuthorityServe(handler, r)
					if !changed || !reflect.DeepEqual(before, s.media.Snapshot()) {
						t.Fatal("failed scan mutated media")
					}
					if change == "cancel" {
						if !aborted || w.Body.Len() != 0 {
							t.Fatal("cancelled error response completed")
						}
						return
					}
					want := 401
					if change == "allowed" {
						want = 409
						if fault == "scan-failure" {
							want = 503
						}
					} else if change == "session-outage" {
						want = 503
					}
					if aborted || w.Code != want || change != "allowed" && strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Fatal("error disclosed old authority", aborted, w.Code, want)
					}
					if change == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
						t.Error("outage policy")
					}
				})
			}
		}
	}
}

func TestMediaMutationHeldReferenceGate(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, action := range []string{"trash", "restore", "delete"} {
			for _, change := range []string{"logout", "cancel", "allowed"} {
				t.Run(route+"/"+action+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
					item, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 6, 6)), media.UploadInput{Filename: "gate.png"}, 8192)
					if err != nil {
						t.Fatal(err)
					}
					if action != "trash" {
						item, err = s.media.Trash(item.ID, item.Version)
						if err != nil {
							t.Fatal(err)
						}
					}
					before := s.media.Snapshot()
					release, fields := s.mediaUsage.HoldValues(nil)
					if len(fields) != 0 {
						release()
						t.Fatal(fields)
					}
					defer func() {
						if release != nil {
							release()
						}
					}()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := mediaMutationRequest(route, action, item, cookie, owner).WithContext(ctx)
					body := make(chan struct{})
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() { close(body) }}
					type result struct {
						w       *httptest.ResponseRecorder
						aborted bool
					}
					done := make(chan result, 1)
					go func() { w, a := commentAuthorityServe(handler, r); done <- result{w, a} }()
					select {
					case <-body:
					case <-time.After(3 * time.Second):
						t.Fatal("body not read")
					}
					select {
					case <-done:
						t.Fatal("mutation crossed held reference gate")
					case <-time.After(40 * time.Millisecond):
					}
					if change == "logout" {
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					}
					if change == "cancel" {
						cancel()
					}
					var got result
					if change == "cancel" {
						select {
						case got = <-done:
						case <-time.After(500 * time.Millisecond):
							t.Fatal("cancelled handler still waiting")
						}
					} else {
						release()
						release = nil
						select {
						case got = <-done:
						case <-time.After(3 * time.Second):
							t.Fatal("handler did not finish")
						}
					}
					if change == "allowed" {
						want := 200
						if route == "form" {
							want = 303
						} else if action == "delete" {
							want = 204
						}
						if got.aborted || got.w.Code != want {
							t.Fatal("allowed gated write", got.aborted, got.w.Code)
						}
						return
					}
					if !reflect.DeepEqual(before, s.media.Snapshot()) {
						t.Error("denied gated mutation changed library")
					}
					if change == "cancel" {
						if !got.aborted || got.w.Body.Len() != 0 {
							t.Error("cancelled response completed")
						}
					} else if got.aborted || got.w.Code != 401 {
						t.Error("revoked gated write completed", got.aborted, got.w.Code)
					}
				})
			}
		}
	}
}

func TestMediaMutationNarrowedAuthority(t *testing.T) {
	for _, change := range []string{auth.CapabilityAdminAccess, auth.CapabilityMediaWrite, "csrf", "duplicate-csrf"} {
		t.Run(change, func(t *testing.T) {
			s, _, _, _, _, _ := newPersistentAdminTestServer(t)
			caps := []string{auth.CapabilityAdminAccess, auth.CapabilityMediaWrite}
			_, users, _, cookie, actor := dashboardAuthorityIdentity(t, s, caps)
			item, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 5, 5)), media.UploadInput{Filename: "narrow.png"}, 8192)
			if err != nil {
				t.Fatal(err)
			}
			before := s.media.Snapshot()
			r := mediaMutationRequest("api", "save", item, cookie, actor)
			r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
				if change == "csrf" {
					r.Header.Set("X-CSRF-Token", "changed")
					return
				}
				if change == "duplicate-csrf" {
					r.Header.Add("X-CSRF-Token", actor.CSRFToken)
					return
				}
				var kept []string
				for _, c := range caps {
					if c != change {
						kept = append(kept, c)
					}
				}
				if err := users.EnsureRoles(t.Context(), []auth.Role{{Slug: "dashboard-role", Name: "Dashboard", Capabilities: kept}}); err != nil {
					t.Error(err)
				}
			}}
			w, aborted := commentAuthorityServe(s.routes(), r)
			if aborted || w.Code != 403 || !reflect.DeepEqual(before, s.media.Snapshot()) {
				t.Fatal("narrowed authority accepted", aborted, w.Code)
			}
		})
	}
}

func TestMediaMutationAuthorityAfterWait(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, action := range []string{"save", "trash", "restore", "delete"} {
			for _, boundary := range []string{"body", "scan"} {
				if boundary == "scan" && (action == "save" || action == "restore") {
					continue
				}
				for _, change := range []string{"logout", "logout-with-fallback", "permission", "suspension", "cancel", "session-outage", "allowed"} {
					t.Run(route+"/"+action+"/"+boundary+"/"+change, func(t *testing.T) {
						t.Parallel()
						s, handler, manager, _, fallback, owner := newPersistentAdminTestServer(t)
						var failSession func()
						if change == "session-outage" {
							m, _, sessions, c, p := dashboardAuthorityIdentity(t, s, nil)
							manager, fallback, owner = m, c, p
							fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
							sessions.SessionStore = fault
							failSession = func() { fault.fail.Store(true) }
						}
						user, cookie, actor := createAndLoginTestUser(t, manager, owner, "media-mutator", "media-mutator@example.test", "Media actor", "administrator")
						png := httpTestPNG(t, 6, 6)
						item, err := s.media.Upload(t.Context(), bytes.NewReader(png), media.UploadInput{Filename: "authority.png", Title: "PRIVATE-MEDIA-ORIGINAL"}, 8192)
						if err != nil {
							t.Fatal(err)
						}
						if action == "restore" || action == "delete" {
							item, err = s.media.Trash(item.ID, item.Version)
							if err != nil {
								t.Fatal(err)
							}
						}
						before := s.media.Snapshot()
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						r := mediaMutationRequest(route, action, item, cookie, actor).WithContext(ctx)
						if change == "logout-with-fallback" {
							r.AddCookie(fallback)
						}
						changed := false
						after := func() {
							if changed {
								return
							}
							changed = true
							switch change {
							case "cancel":
								cancel()
							case "session-outage":
								failSession()
							default:
								autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
							}
						}
						if boundary == "body" {
							r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: after}
						} else {
							s.mediaUsage.SetFeatures(func(context.Context, media.Item) ([]mediausage.Reference, error) { after(); return nil, nil })
						}
						w, aborted := commentAuthorityServe(handler, r)
						if !changed {
							t.Fatal("boundary not reached", w.Code, w.Body.String())
						}
						if change == "allowed" {
							want := 200
							if route == "form" {
								want = 303
							} else if action == "delete" {
								want = 204
							}
							if aborted || w.Code != want || reflect.DeepEqual(before, s.media.Snapshot()) {
								t.Fatal("allowed mutation failed", aborted, w.Code, want)
							}
							return
						}
						if !reflect.DeepEqual(before, s.media.Snapshot()) {
							t.Error("revoked request changed media index")
						}
						_, reader, err := s.media.OpenForManagement(item.ID)
						if err != nil {
							t.Error("revoked request removed object", err)
						} else {
							data, e := io.ReadAll(reader)
							reader.Close()
							if e != nil || !bytes.Equal(data, png) {
								t.Error("object bytes changed", e)
							}
						}
						if change == "cancel" {
							if !aborted || w.Body.Len() != 0 {
								t.Error("cancel not aborted", aborted, w.Code)
							}
							return
						}
						want := 401
						if change == "permission" {
							want = 403
						} else if change == "session-outage" {
							want = 503
						}
						if aborted || w.Code != want || w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "PRIVATE-") {
							t.Error("unsafe denial", aborted, w.Code, want)
						}
						if change == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
							t.Error("session outage policy")
						}
					})
				}
			}
		}
	}
}
