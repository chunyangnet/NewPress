package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/aieditor"
	"newpress.local/newpress/internal/site"
)

// Model the repository's create-if-missing and revision compare-and-swap
// contract. This exercises Manager refresh and HTTP consumers, not PostgreSQL.
type moduleLeaseHTTPRepository struct {
	mu       sync.Mutex
	payload  []byte
	revision string
}

func (r *moduleLeaseHTTPRepository) Load(context.Context) ([]byte, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return bytes.Clone(r.payload), r.revision != "", nil
}

func (r *moduleLeaseHTTPRepository) Create(_ context.Context, revision string, payload []byte) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revision != "" {
		return false, nil
	}
	r.payload, r.revision = bytes.Clone(payload), revision
	return true, nil
}

func (r *moduleLeaseHTTPRepository) CompareAndSwap(_ context.Context, expected, revision string, payload []byte) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if expected != r.revision {
		return false, nil
	}
	r.payload, r.revision = bytes.Clone(payload), revision
	return true, nil
}

func applyModuleLeaseHTTPConflict(local, remote *site.Manager, action, change string, stale site.SettingsSnapshot) error {
	winner := remote.Snapshot()
	winner.Settings.Modules = map[string]bool{"ai": false}
	if change == "unrelated" {
		winner.Settings.Modules = map[string]bool{"comments": false}
	}
	if _, fields, err := remote.Save(winner.Revision, winner.Settings); err != nil || len(fields) != 0 {
		return fmt.Errorf("remote commit: %v %v", fields, err)
	}
	candidate := stale.Settings
	candidate.Identity.Title = "Rejected HTTP fixture edit"
	var err error
	switch action {
	case "reset":
		_, err = local.Reset(stale.Revision)
	case "import":
		preview, previewErr := site.NewManager("", candidate)
		if previewErr != nil {
			return previewErr
		}
		var payload bytes.Buffer
		if exportErr := preview.Export(&payload); exportErr != nil {
			return exportErr
		}
		_, fields, importErr := local.Import(&payload, stale.Revision)
		if len(fields) != 0 {
			return fmt.Errorf("import validation: %v", fields)
		}
		err = importErr
	default:
		_, _, err = local.Save(stale.Revision, candidate)
	}
	if !errors.Is(err, site.ErrRevisionConflict) {
		return fmt.Errorf("losing %s did not refresh: %v", action, err)
	}
	if change == "restarted" {
		current := local.Snapshot()
		current.Settings.Modules["ai"] = true
		if _, fields, err := local.Save(current.Revision, current.Settings); err != nil || len(fields) != 0 {
			return fmt.Errorf("reenable: %v %v", fields, err)
		}
	}
	return nil
}

func TestSiteSettingsConflictRefreshAILease(t *testing.T) {
	const marker = "MODULE-REFRESH-MODEL"
	for _, action := range []string{"save", "import", "reset"} {
		for _, change := range []string{"disabled", "restarted", "unrelated"} {
			for _, upstream := range []string{"completed-result", "waiting-headers"} {
				t.Run(action+"/"+change+"/"+upstream, func(t *testing.T) {
					s, _, _, _, cookie, actor := newPersistentAdminTestServer(t)
					aiAdminAuthoritySettings(t, s)
					bootstrap := s.siteSettings.Snapshot().Settings
					bootstrap.Identity.Title = "HTTP module lease fixture"
					repository := &moduleLeaseHTTPRepository{}
					local, err := site.NewManagerWithRepository(t.Context(), repository, "", bootstrap)
					if err != nil {
						t.Fatal(err)
					}
					remote, err := site.NewManagerWithRepository(t.Context(), repository, "", bootstrap)
					if err != nil {
						t.Fatal(err)
					}
					s.siteSettings = local
					stale := local.Snapshot()
					transition := func() error { return applyModuleLeaseHTTPConflict(local, remote, action, change, stale) }
					started, release := make(chan struct{}), make(chan struct{})
					var releaseOnce, startOnce sync.Once
					defer releaseOnce.Do(func() { close(release) })
					transitionErrors := make(chan error, 1)
					var calls atomic.Int32
					s.aiClient = &aieditor.Client{HTTP: &http.Client{Transport: aiRoundTripper(func(req *http.Request) (*http.Response, error) {
						calls.Add(1)
						startOnce.Do(func() { close(started) })
						if upstream == "waiting-headers" {
							select {
							case <-req.Context().Done():
								return nil, req.Context().Err()
							case <-release:
							}
						} else {
							transitionErrors <- transition()
						}
						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader("{\"data\":[{\"id\":\"" + marker + "\"}]}"))}, nil
					})}}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					request := aiAdminAuthorityRequest(http.MethodPost, "models", cookie, actor, ctx, "{\"provider_id\":\"authority\"}")
					response := httptest.NewRecorder()
					done := make(chan bool, 1)
					go func() { done <- serveAIGenerationBoundary(s.routes(), response, request) }()
					if upstream == "waiting-headers" {
						select {
						case <-started:
						case <-time.After(5 * time.Second):
							t.Fatal("model request did not start")
						}
						if err := transition(); err != nil {
							t.Fatal(err)
						}
						if change == "unrelated" {
							releaseOnce.Do(func() { close(release) })
						}
					}
					var aborted bool
					select {
					case aborted = <-done:
					case <-time.After(400 * time.Millisecond):
						t.Error("request retained after committed disable refresh")
						releaseOnce.Do(func() { close(release) })
						select {
						case aborted = <-done:
						case <-time.After(3 * time.Second):
							t.Fatal("request did not finish after fixture release")
						}
					}
					if upstream == "completed-result" {
						select {
						case err := <-transitionErrors:
							if err != nil {
								t.Fatal(err)
							}
						default:
							t.Fatal("upstream transition did not run")
						}
					}
					want := http.StatusConflict
					if change == "unrelated" {
						want = http.StatusOK
					}
					if aborted || response.Code != want || calls.Load() != 1 || strings.Contains(response.Body.String(), marker) != (want == http.StatusOK) {
						t.Fatal("request crossed refreshed module boundary", aborted, response.Code, want, calls.Load(), response.Body.String())
					}
					if !strings.Contains(response.Header().Get("Cache-Control"), "no-store") || strings.Contains(response.Body.String(), "private-stored-credential") {
						t.Fatal("unsafe response projection")
					}
					if change != "unrelated" && !strings.Contains(response.Body.String(), "ai.inactive") {
						t.Fatal("wrong module error", response.Body.String())
					}
				})
			}
		}
	}
}
