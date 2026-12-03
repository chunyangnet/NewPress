package httpserver

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/media"
	"newpress.local/newpress/internal/mediausage"
)

type mediaCommittedHeaderWriter struct {
	http.ResponseWriter
	ready func() bool
	after func()
}

type mediaErrorHeaderWriter struct {
	http.ResponseWriter
	after func()
}

func (w *mediaErrorHeaderWriter) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	if status >= 200 {
		runAutosaveBoundary(&w.after)
	}
}

func (w *mediaCommittedHeaderWriter) Header() http.Header {
	h := w.ResponseWriter.Header()
	if w.after != nil && w.ready() {
		runAutosaveBoundary(&w.after)
	}
	return h
}

func mediaMutationOutputItem(t *testing.T, s *Server, action string) media.Item {
	t.Helper()
	item, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 7, 5)), media.UploadInput{Filename: "output.png", Title: "PRIVATE-MUTATION-OUTPUT"}, 8192)
	if err != nil {
		t.Fatal(err)
	}
	if action == "restore" || action == "delete" {
		item, err = s.media.Trash(item.ID, item.Version)
		if err != nil {
			t.Fatal(err)
		}
	}
	return item
}

func TestMediaMutationCommittedOutput(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, action := range []string{"save", "trash", "restore", "delete"} {
			for _, boundary := range []string{"prepared", "headers"} {
				// A response without a body cannot retract headers already sent.
				if boundary == "headers" && (route == "form" || action == "delete") {
					continue
				}
				for _, change := range []string{"logout", "logout-with-fallback", "permission", "cancel", "outage", "session-budget", "allowed"} {
					t.Run(route+"/"+action+"/"+boundary+"/"+change, func(t *testing.T) {
						t.Parallel()
						s, handler, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
						user, cookie, actor := createAndLoginTestUser(t, manager, owner, "mutation-output", "mutation-output@example.test", "Mutation output", "administrator")
						item := mediaMutationOutputItem(t, s, action)
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						r := mediaMutationRequest(route, action, item, cookie, actor).WithContext(ctx)
						if change == "logout-with-fallback" {
							r.AddCookie(fallback)
						}
						reached := false
						after := func() {
							reached = true
							switch change {
							case "logout", "logout-with-fallback", "permission":
								autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
							case "cancel":
								cancel()
							case "outage":
								sessions.getErr = errors.New("PRIVATE-MUTATION-SESSION")
							case "session-budget":
								sessions.getErr = context.DeadlineExceeded
							}
						}
						committed := func() bool {
							current, err := s.media.Get(item.ID)
							if action == "delete" {
								return errors.Is(err, media.ErrNotFound)
							}
							return err == nil && current.Version == item.Version+1
						}
						w := httptest.NewRecorder()
						var writer http.ResponseWriter
						if boundary == "prepared" {
							writer = &mediaCommittedHeaderWriter{ResponseWriter: w, ready: committed, after: after}
						} else {
							writer = &mediaWorkHeaderWriter{ResponseWriter: w, after: after}
						}
						aborted := serveAIGenerationBoundary(handler, writer, r)
						if !reached || !committed() {
							t.Fatal("committed result was lost or boundary missing", reached, w.Code)
						}
						if change == "allowed" {
							want := 200
							if route == "form" {
								want = 303
							} else if action == "delete" {
								want = 204
							}
							if aborted || w.Code != want {
								t.Fatal("allowed result lost", aborted, w.Code, want)
							}
							if route == "form" && w.Header().Get("Location") == "" {
								t.Error("missing success redirect")
							}
							if route == "api" && action != "delete" && (w.Body.Len() == 0 || w.Header().Get("ETag") == "") {
								t.Error("missing representation")
							}
							return
						}
						if aborted {
							if w.Body.Len() != 0 {
								t.Error("revoked result body completed")
							}
							return
						}
						want := 401
						if change == "permission" {
							want = 403
						}
						if change == "outage" || change == "session-budget" {
							want = 503
						}
						if change == "cancel" || w.Code != want || w.Header().Get("Location") != "" || w.Header().Get("ETag") != "" || strings.Contains(w.Body.String(), "PRIVATE-") {
							t.Error("revoked committed response completed", aborted, w.Code, want)
						}
					})
				}
			}
		}
	}
}

func TestMediaMutationPreconditionAuthority(t *testing.T) {
	for _, action := range []string{"save", "trash", "restore", "delete", "process"} {
		for _, fault := range []string{"missing", "stale"} {
			for _, boundary := range []string{"resolved", "headers"} {
				for _, change := range []string{"logout", "logout-with-fallback", "permission", "cancel", "outage", "session-budget", "allowed"} {
					t.Run(action+"/"+fault+"/"+boundary+"/"+change, func(t *testing.T) {
						t.Parallel()
						s, handler, manager, _, sessions, fallback, owner := newProfileCommitServer(t)
						user, cookie, actor := createAndLoginTestUser(t, manager, owner, "precondition-output", "precondition-output@example.test", "Precondition output", "administrator")
						item := mediaMutationOutputItem(t, s, action)
						before := s.media.Snapshot()
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						r := mediaMutationRequest("api", action, item, cookie, actor).WithContext(ctx)
						if action == "process" {
							r = mediaWorkRequest(t, "api", action, item, cookie, actor).WithContext(ctx)
						}
						if change == "logout-with-fallback" {
							r.AddCookie(fallback)
						}
						if fault == "missing" {
							r.Header.Del("If-Match")
						} else {
							r.Header.Set("If-Match", `"media-1-v999"`)
						}
						r.Header.Set("X-Request-ID", "media-precondition-check")
						reached := false
						after := func() {
							reached = true
							switch change {
							case "logout", "logout-with-fallback", "permission":
								autosaveAuthorityRevoke(t, manager, owner, user, cookie, change)
							case "cancel":
								cancel()
							case "outage":
								sessions.getErr = errors.New("PRIVATE-PRECONDITION-SESSION")
							case "session-budget":
								sessions.getErr = context.DeadlineExceeded
							}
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
						w := httptest.NewRecorder()
						var writer http.ResponseWriter = w
						if boundary == "headers" {
							writer = &mediaWorkHeaderWriter{ResponseWriter: w, after: after}
						}
						aborted := serveAIGenerationBoundary(handler, writer, r)
						if !reached || !reflect.DeepEqual(before, s.media.Snapshot()) {
							t.Fatal("precondition changed state or boundary missing", reached, w.Code)
						}
						if change != "allowed" && (boundary == "headers" || change == "cancel") {
							if !aborted || w.Body.Len() != 0 {
								t.Error("precondition used revoked authority", aborted, w.Code)
							}
							return
						}
						want := 401
						if change == "permission" {
							want = 403
						}
						if change == "outage" || change == "session-budget" {
							want = 503
						}
						if change == "allowed" {
							want = 412
							if fault == "missing" {
								want = 428
							}
						}
						if aborted || w.Code != want {
							t.Error("wrong precondition response", aborted, w.Code, want)
						}
						if change == "allowed" {
							if !strings.Contains(w.Body.String(), `"current_version":`) || !strings.Contains(w.Body.String(), "media-precondition-check") || fault == "stale" && w.Header().Get("ETag") != mediaAPIETag(item) {
								t.Error("lost recovery metadata")
							}
						} else if w.Header().Get("ETag") != "" || strings.Contains(w.Body.String(), `"current_version":`) {
							t.Error("leaked recovery metadata")
						}
					})
				}
			}
		}
	}
}

func TestMediaMutationErrorOutput(t *testing.T) {
	for _, fault := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"missing", media.ErrNotFound, 404, "media.not_found"},
		{"validation", media.ErrInvalidInput, 422, "media.invalid_input"},
		{"trashed", media.ErrTrashed, 409, "media.already_trashed"},
		{"active", media.ErrNotTrashed, 409, "media.not_trashed"},
		{"referenced", mediausage.ErrInUse, 409, "media.in_use"},
		{"scan", mediausage.ErrUnavailable, 503, "media.references_unavailable"},
		{"corrupt", media.ErrObjectCorrupt, 409, "media.object_unavailable"},
		{"unexpected", errors.New("PRIVATE-INTERNAL-MUTATION-ERROR"), 500, "media.update_failed"},
	} {
		for _, change := range []string{"logout", "cancel", "allowed"} {
			t.Run(fault.name+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, _, manager, _, cookie, actor := newPersistentAdminTestServer(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := mediaMutationRequest("api", "save", media.Item{ID: 1, Version: 1}, cookie, actor).WithContext(ctx)
				r = r.WithContext(context.WithValue(r.Context(), sessionStateKey{}, requestSessionState{principal: actor, token: cookie.Value, ok: true}))
				r = r.WithContext(s.mediaMutationContext(r, actor.CSRFToken))
				r.Header.Set("X-Request-ID", "media-error-check")
				w := httptest.NewRecorder()
				reached := false
				writer := &mediaErrorHeaderWriter{ResponseWriter: w, after: func() {
					reached = true
					if change == "logout" {
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					}
					if change == "cancel" {
						cancel()
					}
				}}
				h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handleMediaAPIError(w, r, 1, fault.err) })
				aborted := serveAIGenerationBoundary(h, writer, r)
				if !reached {
					t.Fatal("error output boundary missing", w.Code)
				}
				if change != "allowed" {
					if !aborted || w.Body.Len() != 0 {
						t.Error("revoked error response completed", aborted, w.Code)
					}
					return
				}
				if aborted || w.Code != fault.status || !strings.Contains(w.Body.String(), fault.code) || !strings.Contains(w.Body.String(), "media-error-check") || strings.Contains(w.Body.String(), "PRIVATE-") {
					t.Error("normal error envelope changed", aborted, w.Code)
				}
			})
		}
	}
}

func TestMediaMutationReferenceBudgetResponse(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, action := range []string{"trash", "delete"} {
			for _, change := range []string{"logout", "cancel", "allowed"} {
				t.Run(route+"/"+action+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, cookie, actor := newPersistentAdminTestServer(t)
					item := mediaMutationOutputItem(t, s, action)
					before := s.media.Snapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					reached := false
					s.mediaUsage.SetFeatures(func(context.Context, media.Item) ([]mediausage.Reference, error) {
						if !reached {
							reached = true
							if change == "logout" {
								if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
									t.Error(err)
								}
							}
							if change == "cancel" {
								cancel()
							}
						}
						return nil, context.DeadlineExceeded
					})
					w, aborted := commentAuthorityServe(handler, mediaMutationRequest(route, action, item, cookie, actor).WithContext(ctx))
					if !reached || !reflect.DeepEqual(before, s.media.Snapshot()) {
						t.Fatal("scan budget changed state or was not reached")
					}
					if change == "cancel" {
						if !aborted || w.Body.Len() != 0 {
							t.Error("cancelled request completed")
						}
						return
					}
					want := 503
					if change == "logout" {
						want = 401
					}
					if aborted || w.Code != want {
						t.Error("live request lost recoverable scan error", aborted, w.Code, want)
					}
				})
			}
		}
	}
}

// A genuine upload holds the library lock while the error handler tries to
// reload current metadata. Cancellation must not depend on that upload ending.
func TestMediaMutationRecoveryStorageWait(t *testing.T) {
	for _, route := range []string{"api", "form", "precondition"} {
		for _, change := range []string{"cancel", "logout", "allowed"} {
			t.Run(route+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, sessions, cookie, actor := newProfileCommitServer(t)
				item := mediaMutationOutputItem(t, s, "save")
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
				go func() {
					_, err := s.media.Upload(ctx, bytes.NewReader(httpTestPNG(t, 7, 5)), media.UploadInput{Filename: "output.png", Title: "PRIVATE-MUTATION-OUTPUT"}, 8192)
					uploadDone <- err
				}()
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
					t.Fatal("storage lock not reached")
				}
				requestCtx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := mediaMutationRequest(route, "save", item, cookie, actor).WithContext(requestCtx)
				if route == "precondition" {
					r.Header.Set("If-Match", `"media-1-v999"`)
				} else {
					r = r.WithContext(context.WithValue(r.Context(), sessionStateKey{}, requestSessionState{principal: actor, token: cookie.Value, ok: true}))
					r = r.WithContext(s.mediaMutationContext(r, actor.CSRFToken))
				}
				resolved := make(chan struct{})
				sessions.afterTouch = func(int) { sessions.afterTouch = nil; close(resolved) }
				var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if route == "api" {
						s.handleMediaAPIError(w, r, item.ID, media.ErrVersionConflict)
					} else {
						s.handleMediaMutationError(w, r, actor, item.ID, media.UpdateInput{Title: "Submitted"}, media.ErrInvalidInput)
					}
				})
				if route == "precondition" {
					h = handler
				}
				type response struct {
					w       *httptest.ResponseRecorder
					aborted bool
				}
				done := make(chan response, 1)
				go func() { w, a := commentAuthorityServe(h, r); done <- response{w, a} }()
				select {
				case <-resolved:
				case <-time.After(3 * time.Second):
					t.Fatal("error handler not entered")
				}
				select {
				case <-done:
					t.Fatal("reload crossed held lock")
				case <-time.After(30 * time.Millisecond):
				}
				if change == "cancel" {
					cancel()
				} else {
					if change == "logout" {
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					}
					close(release)
					released = true
				}
				var got response
				select {
				case got = <-done:
				case <-time.After(750 * time.Millisecond):
					t.Error("cancelled recovery still waits for storage")
					close(release)
					released = true
					select {
					case got = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("recovery never ended")
					}
				}
				if change == "cancel" {
					if !got.aborted || got.w.Body.Len() != 0 {
						t.Error("cancelled recovery returned body")
					}
					return
				}
				want := 401
				if change == "allowed" {
					want = 412
					if route == "form" {
						want = 422
					}
				}
				if got.aborted || got.w.Code != want {
					t.Error("recovery response", got.aborted, got.w.Code, want)
				}
			})
		}
	}
}

func TestMediaMutationVersionChangedDuringBody(t *testing.T) {
	for _, action := range []string{"save", "process"} {
		for _, change := range []string{"logout", "cancel", "allowed"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, cookie, actor := newPersistentAdminTestServer(t)
				item := mediaMutationOutputItem(t, s, action)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := mediaMutationRequest("api", action, item, cookie, actor).WithContext(ctx)
				if action == "process" {
					r = mediaWorkRequest(t, "api", action, item, cookie, actor).WithContext(ctx)
				}
				var latest media.Item
				r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
					var err error
					latest, err = s.media.Update(item.ID, item.Version, media.UpdateInput{Title: "Concurrent update"})
					if err != nil {
						t.Error(err)
					}
				}}
				w := httptest.NewRecorder()
				reached := false
				writer := &mediaErrorHeaderWriter{ResponseWriter: w, after: func() {
					reached = true
					if change == "logout" {
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					}
					if change == "cancel" {
						cancel()
					}
				}}
				aborted := serveAIGenerationBoundary(handler, writer, r)
				current, err := s.media.Get(item.ID)
				if !reached || latest.Version != item.Version+1 || err != nil || current != latest {
					t.Fatal("conflict lost concurrent version", reached, err)
				}
				if change != "allowed" {
					if !aborted || w.Body.Len() != 0 {
						t.Error("revoked conflict body completed", aborted, w.Code)
					}
					return
				}
				if aborted || w.Code != 412 || w.Header().Get("ETag") != mediaAPIETag(latest) || !strings.Contains(w.Body.String(), `"current_version":2`) {
					t.Error("conflict recovery metadata changed", aborted, w.Code)
				}
			})
		}
	}
}
