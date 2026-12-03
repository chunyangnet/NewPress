package httpserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/community"
	"newpress.local/newpress/internal/feedback"
)

type communityOutputCircleStore struct {
	community.Store
	afterGet, afterList func()
	gets, atGet         int
	getErr              error
}

func (s *communityOutputCircleStore) Get(ctx context.Context, slug string) (community.Circle, error) {
	c, err := s.Store.Get(ctx, slug)
	s.gets++
	if s.atGet == 0 || s.gets == s.atGet {
		runAutosaveBoundary(&s.afterGet)
	}
	if s.getErr != nil {
		return community.Circle{}, s.getErr
	}
	return c, err
}
func (s *communityOutputCircleStore) List(ctx context.Context) ([]community.Circle, error) {
	c, err := s.Store.List(ctx)
	runAutosaveBoundary(&s.afterList)
	return c, err
}

type communityOutputFeedbackStore struct {
	feedback.Store
	afterGet, afterList func()
	getErr              error
}

func (s *communityOutputFeedbackStore) Get(ctx context.Context, slug string) (feedback.Board, error) {
	b, err := s.Store.Get(ctx, slug)
	runAutosaveBoundary(&s.afterGet)
	if s.getErr != nil {
		return feedback.Board{}, s.getErr
	}
	return b, err
}

func TestCommunityOutputCancellationAndSessionOutage(t *testing.T) {
	for _, endpoint := range []string{"circle-export", "feedback-export", "circle-download"} {
		for _, boundary := range []string{"snapshot-cancel", "check-cancel", "check-outage"} {
			t.Run(endpoint+"/"+boundary, func(t *testing.T) {
				t.Parallel()
				s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
				_, _, sessions, cookie, owner := dashboardAuthorityIdentity(t, s, nil)
				fault := &aiGenerationFaultStore{SessionStore: sessions.SessionStore}
				sessions.SessionStore = fault
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				changed := false
				after := func() {
					changed = true
					if boundary == "check-outage" {
						fault.fail.Store(true)
					} else {
						cancel()
					}
				}
				path := "/api/v1/community/circles/authority/export"
				if endpoint == "feedback-export" {
					base := privateReadFeedbackFixture(t, s, owner)
					wrapped := &communityOutputFeedbackStore{Store: base}
					if boundary == "snapshot-cancel" {
						wrapped.afterGet = after
						wrapped.getErr = context.Canceled
					} else {
						wrapped.afterList = after
					}
					s.SetFeedbackStore(wrapped)
					path = "/api/v1/feedback/read-exports/export"
				} else {
					base := attachmentAuthorityCircle(t, s, owner)
					actor := community.Actor{ID: owner.UserID, Admin: true}
					if endpoint == "circle-download" {
						c, _ := base.Get(t.Context(), "authority")
						file, _, err := s.circleFiles.Upload(t.Context(), base, c.Slug, actor, "failure-download-file", c.Version, "private.txt", strings.NewReader("PRIVATE-EXPORT-MARKER"), time.Now().UTC())
						if err != nil {
							t.Fatal(err)
						}
						path = "/api/v1/community/circles/authority/attachments/" + file.ID
					} else {
						attachmentAuthorityApply(t, base, actor, community.Command{Action: "topic", Title: "Private export", Body: "PRIVATE-EXPORT-MARKER", Kind: "discussion"})
					}
					wrapped := &communityOutputCircleStore{Store: base}
					if boundary == "snapshot-cancel" {
						wrapped.afterGet = after
						wrapped.getErr = context.Canceled
					} else if endpoint == "circle-download" {
						wrapped.atGet = 2
						wrapped.afterGet = after
					} else {
						wrapped.afterList = after
					}
					s.SetCommunityStore(wrapped)
				}
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+path, nil).WithContext(ctx)
				r.AddCookie(cookie)
				w, aborted := commentAuthorityServe(handler, r)
				if !changed {
					t.Fatal("failure boundary not reached", w.Code)
				}
				if boundary == "check-outage" {
					if aborted || w.Code != 503 || strings.Contains(w.Body.String(), "PRIVATE-") || len(w.Result().Cookies()) != 0 {
						t.Fatal("session outage mishandled", aborted, w.Code)
					}
				} else if !aborted || w.Body.Len() != 0 {
					t.Fatal("cancelled output wrote a response", aborted, w.Code, w.Body.Len())
				}
			})
		}
	}
}
func (s *communityOutputFeedbackStore) List(ctx context.Context) ([]feedback.Board, error) {
	b, err := s.Store.List(ctx)
	runAutosaveBoundary(&s.afterList)
	return b, err
}

func TestCommunityOutputRechecksModuleAfterReads(t *testing.T) {
	for _, endpoint := range []string{"circle-export", "feedback-export", "circle-download"} {
		for _, boundary := range []string{"snapshot", "final-check", "allowed"} {
			t.Run(endpoint+"/"+boundary, func(t *testing.T) {
				t.Parallel()
				s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
				changed := false
				module := "community"
				if endpoint == "feedback-export" {
					module = "feedback"
				}
				after := func() {
					changed = true
					if boundary != "allowed" {
						accountAuthorityModule(t, s, module, false)
					}
				}
				path := "/api/v1/community/circles/authority/export"
				if endpoint == "feedback-export" {
					base := privateReadFeedbackFixture(t, s, owner)
					wrapped := &communityOutputFeedbackStore{Store: base}
					if boundary == "final-check" {
						wrapped.afterList = after
					} else {
						wrapped.afterGet = after
					}
					s.SetFeedbackStore(wrapped)
					path = "/api/v1/feedback/read-exports/export"
				} else {
					base := attachmentAuthorityCircle(t, s, owner)
					actor := community.Actor{ID: owner.UserID, Admin: true}
					if endpoint == "circle-download" {
						c, _ := base.Get(t.Context(), "authority")
						file, _, err := s.circleFiles.Upload(t.Context(), base, c.Slug, actor, "module-download-file", c.Version, "private.txt", strings.NewReader("PRIVATE-EXPORT-MARKER"), time.Now().UTC())
						if err != nil {
							t.Fatal(err)
						}
						path = "/api/v1/community/circles/authority/attachments/" + file.ID
					} else {
						attachmentAuthorityApply(t, base, actor, community.Command{Action: "topic", Title: "Private export", Body: "PRIVATE-EXPORT-MARKER", Kind: "discussion"})
					}
					wrapped := &communityOutputCircleStore{Store: base}
					if boundary == "final-check" {
						if endpoint == "circle-download" {
							wrapped.atGet = 2
							wrapped.afterGet = after
						} else {
							wrapped.afterList = after
						}
					} else {
						wrapped.afterGet = after
					}
					s.SetCommunityStore(wrapped)
				}
				r := httptest.NewRequest(http.MethodGet, "https://example.test"+path, nil)
				r.AddCookie(cookie)
				w, aborted := commentAuthorityServe(handler, r)
				if !changed {
					t.Fatal("boundary not reached", w.Code)
				}
				if boundary == "allowed" {
					if aborted || w.Code != 200 || !strings.Contains(w.Body.String(), "PRIVATE-EXPORT-MARKER") {
						t.Fatal("authorized read failed", aborted, w.Code)
					}
				} else if aborted || w.Code != 404 || strings.Contains(w.Body.String(), "PRIVATE-EXPORT-MARKER") || w.Header().Get("Content-Disposition") != "" {
					t.Fatal("disabled module returned protected content", aborted, w.Code)
				}
			})
		}
	}
}

func TestCommunityOutputModuleDisableAbortsTransport(t *testing.T) {
	for _, endpoint := range []string{"circle-export", "feedback-export", "circle-download"} {
		t.Run(endpoint, func(t *testing.T) {
			t.Parallel()
			s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
			path, module, wantBytes := "/api/v1/community/circles/authority/export", "community", privateResponseCheckBytes
			if endpoint == "feedback-export" {
				privateReadFeedbackFixture(t, s, owner)
				path, module, wantBytes = "/api/v1/feedback/read-exports/export", "feedback", 3
			} else {
				base := attachmentAuthorityCircle(t, s, owner)
				actor := community.Actor{ID: owner.UserID, Admin: true}
				if endpoint == "circle-export" {
					for range 25 {
						attachmentAuthorityApply(t, base, actor, community.Command{Action: "topic", Title: "Export topic", Body: strings.Repeat("<", 9000), Kind: "discussion"})
					}
				} else {
					c, _ := base.Get(t.Context(), "authority")
					file, _, err := s.circleFiles.Upload(t.Context(), base, c.Slug, actor, "module-large-download", c.Version, "large.txt", strings.NewReader(strings.Repeat("private payload ", 150000)), time.Now().UTC())
					if err != nil {
						t.Fatal(err)
					}
					path = "/api/v1/community/circles/authority/attachments/" + file.ID
				}
			}
			var changed atomic.Bool
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(&storageAfterWrite{ResponseWriter: w, after: func() {
					w.(http.Flusher).Flush()
					accountAuthorityModule(t, s, module, false)
					changed.Store(true)
				}}, r)
			}))
			defer local.Close()
			r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, local.URL+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			r.AddCookie(cookie)
			response, err := local.Client().Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, readErr := io.ReadAll(response.Body)
			if !changed.Load() || response.StatusCode != 200 || len(body) != wantBytes || !errors.Is(readErr, io.ErrUnexpectedEOF) {
				t.Fatal("transport completed after module disable", changed.Load(), response.StatusCode, len(body), wantBytes, readErr)
			}
		})
	}
}

func TestCommunityOutputExportWriteFailureAborts(t *testing.T) {
	for _, failure := range []string{"short-write", "write-error"} {
		t.Run(failure, func(t *testing.T) {
			s, handler, _, _, cookie, owner := newPersistentAdminTestServer(t)
			base := attachmentAuthorityCircle(t, s, owner)
			attachmentAuthorityApply(t, base, community.Actor{ID: owner.UserID, Admin: true}, community.Command{Action: "topic", Title: "Export", Body: "Private body", Kind: "discussion"})
			w := &aiGenerationBoundaryWriter{ResponseRecorder: httptest.NewRecorder()}
			w.write = func(p []byte) (int, error) {
				if failure == "write-error" {
					return 0, errors.New("output disconnected")
				}
				return w.ResponseRecorder.Write(p[:len(p)/2])
			}
			r := httptest.NewRequest(http.MethodGet, "https://example.test/api/v1/community/circles/authority/export", nil)
			r.AddCookie(cookie)
			if !serveAIGenerationBoundary(handler, w, r) {
				t.Fatal("failed export was treated as a complete response")
			}
		})
	}
}
