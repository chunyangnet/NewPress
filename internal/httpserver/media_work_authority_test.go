package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/media"
)

func mediaWorkRequest(t *testing.T, route, action string, item media.Item, cookie *http.Cookie, actor auth.Principal) *http.Request {
	t.Helper()
	if action == "upload" {
		if route == "api" {
			return mediaAPIUploadRequest(t, cookie.Value, actor.CSRFToken, "work.png", httpTestPNG(t, 7, 5))
		}
		return mediaUploadRequest(t, cookie.Value, actor.CSRFToken, "work.png", httpTestPNG(t, 7, 5), "Uploaded", "", "")
	}
	if route == "form" {
		return authenticatedMediaFormRequest(fmt.Sprintf("https://example.test/admin/media/%d/process/", item.ID), url.Values{"csrf_token": {actor.CSRFToken}, "version": {strconv.FormatInt(item.Version, 10)}, "focal_x": {"70"}, "focal_y": {"30"}}, cookie.Value)
	}
	r := mediaLifecycleRequest("POST", fmt.Sprintf("/api/v1/admin/media/%d/process", item.ID), `{"focal_x":70,"focal_y":30}`, cookie.Value, actor.CSRFToken, mediaAPIETag(item))
	r.Header.Set("Content-Type", "application/json")
	return r
}

type mediaWorkHeaderWriter struct {
	http.ResponseWriter
	after func()
}

func (w *mediaWorkHeaderWriter) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	if status >= 200 && status < 500 {
		runAutosaveBoundary(&w.after)
	}
}

func TestMediaWorkErrorPageAuthority(t *testing.T) {
	for _, action := range []string{"upload", "process", "save"} {
		for _, boundary := range []string{"view", "headers"} {
			for _, change := range []string{"logout", "cancel", "session-outage", "allowed"} {
				t.Run(action+"/"+boundary+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, sessions, cookie, actor := newProfileCommitServer(t)
					item, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 8, 6)), media.UploadInput{Filename: "private.png", Title: "PRIVATE-ERROR-MEDIA"}, 8192)
					if err != nil {
						t.Fatal(err)
					}
					before := s.media.Snapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var r *http.Request
					switch action {
					case "upload":
						r = mediaUploadRequest(t, cookie.Value, actor.CSRFToken, "bad.bin", []byte("invalid unknown binary"), "Changed", "", "")
					case "process":
						r = authenticatedMediaFormRequest(fmt.Sprintf("https://example.test/admin/media/%d/process/", item.ID), url.Values{"csrf_token": {actor.CSRFToken}, "version": {strconv.FormatInt(item.Version, 10)}, "focal_x": {"101"}, "focal_y": {"50"}}, cookie.Value)
					case "save":
						r = authenticatedMediaFormRequest(fmt.Sprintf("https://example.test/admin/media/%d/edit/", item.ID), url.Values{"csrf_token": {actor.CSRFToken}, "version": {strconv.FormatInt(item.Version, 10)}, "action": {"save"}, "title": {strings.Repeat("x", 1000)}, "alt_text": {""}, "caption": {""}}, cookie.Value)
					}
					r = r.WithContext(ctx)
					changed := false
					after := func() {
						changed = true
						switch change {
						case "logout":
							if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
								t.Error(err)
							}
						case "cancel":
							cancel()
						case "session-outage":
							sessions.getErr = errors.New("PRIVATE-WORK-ERROR")
						}
					}
					w := httptest.NewRecorder()
					var writer http.ResponseWriter = w
					if boundary == "view" {
						s.repository = &settingsPageReadRepository{Repository: s.repository, afterList: after}
					} else {
						writer = &mediaWorkHeaderWriter{ResponseWriter: w, after: after}
					}
					aborted := serveAIGenerationBoundary(handler, writer, r)
					if !changed {
						t.Fatal("error page boundary not reached", w.Code)
					}
					if !reflect.DeepEqual(before, s.media.Snapshot()) {
						t.Fatal("invalid work changed state")
					}
					if change == "allowed" {
						if aborted || w.Code != 422 || !strings.Contains(w.Body.String(), "PRIVATE-ERROR-MEDIA") {
							t.Fatal("valid error page lost", aborted, w.Code)
						}
						return
					}
					if boundary == "headers" || change == "cancel" {
						if !aborted || w.Body.Len() != 0 {
							t.Fatal("revoked error page completed", aborted, w.Code)
						}
						return
					}
					want := 401
					if change == "session-outage" {
						want = 503
					}
					if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Fatal("private error page exposed", aborted, w.Code, want)
					}
				})
			}
		}
	}
}

func TestMediaWorkOutputAfterCommit(t *testing.T) {
	for _, action := range []string{"upload", "process", "duplicate", "duplicate-trash"} {
		for _, change := range []string{"logout", "cancel", "allowed"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, cookie, actor := newPersistentAdminTestServer(t)
				var item media.Item
				var err error
				if action != "upload" {
					width, height, source := 8, 6, "media-library"
					if strings.HasPrefix(action, "duplicate") {
						width, height, source = 7, 5, "media-api"
					}
					item, err = s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, width, height)), media.UploadInput{Filename: "work.png", Title: "PRIVATE-WORK-OUTPUT", UploadSource: source}, 8192)
					if err != nil {
						t.Fatal(err)
					}
					if action == "duplicate-trash" {
						item, err = s.media.Trash(item.ID, item.Version)
						if err != nil {
							t.Fatal(err)
						}
					}
				}
				requestAction := action
				if strings.HasPrefix(action, "duplicate") {
					requestAction = "upload"
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := mediaWorkRequest(t, "api", requestAction, item, cookie, actor).WithContext(ctx)
				recorder := httptest.NewRecorder()
				reached := false
				w := &mediaWorkHeaderWriter{ResponseWriter: recorder, after: func() {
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
				aborted := serveAIGenerationBoundary(handler, w, r)
				if !reached {
					t.Fatal("output boundary not reached", recorder.Code)
				}
				if s.media.Snapshot().Count != 1 {
					t.Fatal("committed operation was rolled back after response started")
				}
				current, err := s.media.Get(1)
				if err != nil {
					t.Fatal(err)
				}
				if action == "process" && current.Version != item.Version+1 {
					t.Fatal("processing was not committed")
				}
				if change == "allowed" {
					if aborted || recorder.Body.Len() == 0 {
						t.Fatal("allowed output missing")
					}
				} else if !aborted || recorder.Body.Len() != 0 {
					t.Fatal("revoked response body completed", aborted, recorder.Code)
				}
			})
		}
	}
}

func TestMediaWorkProcessingDeadlineClassification(t *testing.T) {
	for _, change := range []string{"budget", "request-cancel", "logout"} {
		t.Run(change, func(t *testing.T) {
			s, _, manager, _, cookie, actor := newPersistentAdminTestServer(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := mediaWorkRequest(t, "api", "process", media.Item{ID: 1, Version: 1}, cookie, actor).WithContext(ctx)
			// Direct helper invocation has no middleware cache; pin the selected
			// session exactly as the normal routes middleware does.
			r = r.WithContext(context.WithValue(r.Context(), sessionStateKey{}, requestSessionState{principal: actor, token: cookie.Value, ok: true}))
			r = r.WithContext(s.mediaMutationContext(r, actor.CSRFToken))
			if change == "request-cancel" {
				cancel()
			}
			if change == "logout" {
				if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
					t.Fatal(err)
				}
			}
			w := httptest.NewRecorder()
			handled := false
			aborted := serveAIGenerationBoundary(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handled = s.mediaWorkAccessError(w, r, fmt.Errorf("processing budget: %w", context.DeadlineExceeded))
			}), w, r)
			if change == "budget" {
				status, _, _ := imageProcessingError(context.DeadlineExceeded)
				if handled || aborted || status != 503 {
					t.Fatal("processing budget confused with client cancel")
				}
			}
			if change == "request-cancel" && !aborted {
				t.Fatal("client cancellation not aborted")
			}
			if change == "logout" && (!handled || aborted || w.Code != 401) {
				t.Fatal("deadline concealed revoked authority", handled, aborted, w.Code)
			}
		})
	}
}

func TestMediaWorkMalformedUploadAuthority(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, change := range []string{"logout", "cancel", "session-outage", "allowed"} {
			t.Run(route+"/"+change, func(t *testing.T) {
				t.Parallel()
				s, handler, manager, _, sessions, cookie, actor := newProfileCommitServer(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := mediaWorkRequest(t, route, "upload", media.Item{}, cookie, actor).WithContext(ctx)
				r.Body = &mediaAuthorityBody{ReadCloser: http.NoBody, onRead: func() {
					switch change {
					case "logout":
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Error(err)
						}
					case "cancel":
						cancel()
					case "session-outage":
						sessions.getErr = errors.New("PRIVATE-UPLOAD-FAULT")
					}
				}}
				w, aborted := commentAuthorityServe(handler, r)
				if s.media.Snapshot().Count != 0 {
					t.Fatal("malformed upload committed")
				}
				if change == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Fatal("malformed cancelled upload not aborted")
					}
					return
				}
				want := 401
				if change == "allowed" {
					want = 400
				}
				if change == "session-outage" {
					want = 503
				}
				if aborted || w.Code != want || strings.Contains(w.Body.String(), "PRIVATE-") {
					t.Fatal("malformed upload reused authority", aborted, w.Code, want)
				}
			})
		}
	}
}

func TestMediaWorkAuthorityAfterBody(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, action := range []string{"upload", "process"} {
			for _, change := range []string{"logout", "logout-with-fallback", "permission", "suspension", "cancel", "session-outage", "allowed"} {
				t.Run(route+"/"+action+"/"+change, func(t *testing.T) {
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
					user, cookie, actor := createAndLoginTestUser(t, manager, owner, "media-worker", "worker@example.test", "Worker", "administrator")
					var item media.Item
					if action == "process" {
						var err error
						item, err = s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 8, 6)), media.UploadInput{Filename: "work.png", Title: "PRIVATE-MEDIA-WORK"}, 8192)
						if err != nil {
							t.Fatal(err)
						}
					}
					before := s.media.Snapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := mediaWorkRequest(t, route, action, item, cookie, actor).WithContext(ctx)
					if change == "logout-with-fallback" {
						r.AddCookie(fallback)
					}
					changed := false
					r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() {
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
					}}
					w, aborted := commentAuthorityServe(handler, r)
					if !changed {
						t.Fatal("body boundary not reached", w.Code)
					}
					if change == "allowed" {
						want := 200
						if action == "upload" {
							want = 201
						}
						if route == "form" {
							want = 303
						}
						if aborted || w.Code != want || reflect.DeepEqual(before, s.media.Snapshot()) {
							t.Fatal("allowed work failed", aborted, w.Code, want)
						}
						return
					}
					if !reflect.DeepEqual(before, s.media.Snapshot()) {
						t.Error("revoked work changed media")
					}
					if change == "cancel" {
						if !aborted || w.Body.Len() != 0 {
							t.Error("cancelled work did not abort", aborted, w.Code)
						}
						return
					}
					want := 401
					if change == "permission" {
						want = 403
					}
					if change == "session-outage" {
						want = 503
					}
					loginRedirect := route == "form" && action == "upload" && (change == "logout" || change == "logout-with-fallback" || change == "suspension")
					if loginRedirect {
						want = http.StatusSeeOther
					}
					locationOK := w.Header().Get("Location") == ""
					if loginRedirect {
						locationOK = strings.HasPrefix(w.Header().Get("Location"), "/admin/login/")
					}
					if aborted || w.Code != want || !locationOK || strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Error("unsafe work denial", aborted, w.Code, want)
					}
					if change == "session-outage" && (w.Header().Get("Set-Cookie") != "" || w.Header().Get("Retry-After") != "5") {
						t.Error("outage policy lost")
					}
				})
			}
		}
	}
}

func TestMediaWorkAuthorityDuringStorage(t *testing.T) {
	for _, route := range []string{"api", "form"} {
		for _, action := range []string{"upload", "process"} {
			for _, change := range []string{"logout", "cancel", "session-outage", "allowed"} {
				t.Run(route+"/"+action+"/"+change, func(t *testing.T) {
					t.Parallel()
					s, handler, manager, _, sessions, cookie, actor := newProfileCommitServer(t)
					var item media.Item
					var err error
					if action == "process" {
						item, err = s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 8, 6)), media.UploadInput{Filename: "work.png", Title: "PRIVATE-LATE-WORK"}, 8192)
						if err != nil {
							t.Fatal(err)
						}
					}
					before := s.media.Snapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := mediaWorkRequest(t, route, action, item, cookie, actor).WithContext(ctx)
					sessions.gets, sessions.touches = 0, 0
					reached := false
					target := 4
					if action == "process" {
						target = 5
					}
					sessions.afterTouch = func(count int) {
						if count != target {
							return
						}
						sessions.afterTouch = nil
						reached = true
						switch change {
						case "logout":
							if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
								t.Error(err)
							}
						case "cancel":
							cancel()
						case "session-outage":
							sessions.getErr = errors.New("PRIVATE-LATE-FAULT")
						}
					}
					w, aborted := commentAuthorityServe(handler, r)
					if !reached {
						t.Fatal("storage authorization boundary not reached", sessions.touches, w.Code)
					}
					if change == "allowed" {
						want := 200
						if action == "upload" {
							want = 201
						}
						if route == "form" {
							want = 303
						}
						if aborted || w.Code != want || reflect.DeepEqual(before, s.media.Snapshot()) {
							t.Fatal("allowed storage work failed", aborted, w.Code)
						}
						return
					}
					if !reflect.DeepEqual(before, s.media.Snapshot()) {
						t.Error("revoked storage work committed")
					}
					if change == "cancel" {
						if !aborted || w.Body.Len() != 0 {
							t.Error("cancelled storage work returned body", aborted, w.Code)
						}
						return
					}
					want := 401
					if change == "session-outage" {
						want = 503
					}
					if aborted || w.Code != want || w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "PRIVATE-") {
						t.Error("revoked storage work disclosed data", aborted, w.Code, want)
					}
				})
			}
		}
	}
}
