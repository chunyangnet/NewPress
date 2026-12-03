package objectstorage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFileConditionsSavePersistsWithoutReinterpretingMedia(t *testing.T) {
	s, manager, library, _ := storageFixture(t)
	t.Cleanup(s.Close)
	storageUpload(t, library)
	if err := s.cycle(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, err := s.Status()
	if err != nil || before.Counts["synced"] != 1 {
		t.Fatalf("missing original receipt: %v %+v", err, before.Counts)
	}
	identity := profileIdentity(s.settings.Profiles[0])
	var built []string
	s.factory = func(p Profile) (Backend, error) {
		built = append(built, p.FileConditions)
		return &memoryBackend{objects: map[string][]byte{}, metadata: map[string]ObjectInfo{}}, nil
	}
	for _, contract := range []string{"create", "create-delete", ""} {
		config := sanitized(s.settings).Settings
		previous := s.settings.Profiles[0]
		config.Profiles[0].FileConditions = contract
		saved, err := s.Save(config, nil)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Profiles[0].FileConditions != contract || saved.ProfileViews[0].FileConditions != contract ||
			!saved.ProfileViews[0].SecretSaved || saved.Profiles[0].SecretKey != "" {
			t.Fatal("save lost the declaration or credential projection")
		}
		if s.settings.Profiles[0].SecretKey != previous.SecretKey || profileIdentity(s.settings.Profiles[0]) != identity {
			t.Fatal("declaration change reinterpreted existing objects or discarded credentials")
		}
		if _, err := s.backend(previous); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale contract reused a backend: %v", err)
		}
		if _, err := s.backend(s.settings.Profiles[0]); err != nil {
			t.Fatal(err)
		}
		if len(built) == 0 || built[len(built)-1] != contract {
			t.Fatal("backend kept the previous contract")
		}
	}
	if len(built) != 3 {
		t.Fatalf("expected a new backend for each saved contract, got %v", built)
	}
	restarted := New(manager, library)
	t.Cleanup(restarted.Close)
	status, err := restarted.Status()
	if err != nil || status.Settings.Profiles[0].FileConditions != "" || status.Counts["synced"] != 1 {
		t.Fatalf("restart lost the current contract or existing receipt: %v %+v", err, status)
	}
	// Persist a nonempty contract as well; absence is backwards compatible.
	config := status.Settings.Settings
	config.Profiles[0].FileConditions = "create-delete"
	if _, err := restarted.Save(config, nil); err != nil {
		t.Fatal(err)
	}
	reloaded := New(manager, library)
	t.Cleanup(reloaded.Close)
	status, err = reloaded.Status()
	if err != nil || status.Settings.Profiles[0].FileConditions != "create-delete" || status.Counts["synced"] != 1 {
		t.Fatal("saved contract did not survive restart", err)
	}
}

func TestFileConditionsRejectInvalidDeclarations(t *testing.T) {
	for _, tc := range []struct{ provider, value string }{
		{"s3-compatible", "automatic"}, {"s3", "CREATE"}, {"webdav", "unknown"},
		{"r2", "create-delete"}, {"oss", "create-delete"}, {"cos", "create-delete"},
		{"cloudreve", "create"}, {"qiniu", "create"},
	} {
		t.Run(tc.provider+"/"+tc.value, func(t *testing.T) {
			s, _, _, _ := storageFixture(t)
			t.Cleanup(s.Close)
			config := sanitized(s.settings).Settings
			config.Profiles[0].Provider, config.Profiles[0].FileConditions = tc.provider, tc.value
			if _, err := s.Save(config, nil); err == nil {
				t.Fatal("invalid declaration saved")
			}
			if s.settings.Version != config.Version || s.settings.Profiles[0].FileConditions != "" {
				t.Fatal("rejected save changed live settings")
			}
		})
	}
}

func TestWebDAVConditionalCreateRequiresDeclaredGenericContract(t *testing.T) {
	b, d := newConditionalDAV(t, "webdav")
	b.profile.FileConditions = ""
	if err := b.PutIfAbsent(t.Context(), "result.txt", strings.NewReader("copy"), conditionalUploadInfo("copy")); err == nil {
		t.Fatal("generic DAV created an object without a declared contract")
	}
	if len(d.calls) != 0 {
		t.Fatal("unsupported contract sent remote requests", d.calls)
	}
}

func TestWebDAVConcurrentConditionalCreatePreservesWinner(t *testing.T) {
	b, d := newConditionalDAV(t, "cloudreve")
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, payload := range []string{"first", "second"} {
		go func() {
			<-start
			results <- b.PutIfAbsent(t.Context(), "result.txt", strings.NewReader(payload), conditionalUploadInfo(payload))
		}()
	}
	close(start)
	won, conflicts := 0, 0
	for range 2 {
		err := <-results
		if err == nil {
			won++
		} else if errors.Is(err, ErrTargetExists) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if won != 1 || conflicts != 1 || len(d.files) != 2 {
		t.Fatalf("not exactly one winner and one retained staging file: %d %d %#v", won, conflicts, d.files)
	}
	if got := d.files["/dav/result.txt"]; got != "first" && got != "second" {
		t.Fatal("winner bytes lost", got)
	}
}

// The server commits the mutation and loses its response. A real request
// deadline must preserve the partial result without retrying or cleanup writes.
func TestRemoteFileDeadlineRetainsCommittedPhase(t *testing.T) {
	for _, phase := range []string{"MOVE", "DELETE"} {
		t.Run(phase, func(t *testing.T) {
			dav := &conditionalDAVFixture{files: map[string]string{"/dav/assets/source.txt": "original"}}
			var committed atomic.Bool
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != phase {
					dav.ServeHTTP(w, r)
					return
				}
				recorder := httptest.NewRecorder()
				dav.ServeHTTP(recorder, r)
				if recorder.Code == http.StatusCreated || recorder.Code == http.StatusNoContent {
					committed.Store(true)
				}
				<-r.Context().Done()
			}))
			defer remote.Close()
			backend, err := newWebDAVBackend(Profile{Provider: "webdav", Endpoint: remote.URL + "/dav", Username: "fixture", Password: "secret", AllowHTTP: true, AllowPrivate: true, TimeoutSeconds: 10, FileConditions: "create-delete"})
			if err != nil {
				t.Fatal(err)
			}
			s, _, _, _ := storageFixture(t)
			t.Cleanup(s.Close)
			s.factory = func(Profile) (Backend, error) { return backend, nil }
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if phase == "MOVE" {
				err = s.RemoteUpload(ctx, "primary", "assets/result.txt", s.settings.Version, strings.NewReader("original"), "text/plain")
				var staged *stagedFileError
				if !errors.As(err, &staged) || staged.key != "" || !strings.Contains(PublicError(err), "发布结果未确认") {
					t.Errorf("deadline lost publication phase or exposed unchecked path: %v", err)
				}
			} else {
				err = s.RemoteAction(ctx, "primary", "assets/source.txt", "primary", "assets/result.txt", "move", s.settings.Version)
				var partial *MoveIncompleteError
				if !errors.As(err, &partial) || !strings.Contains(PublicError(err), "目标已复制") || !strings.Contains(PublicError(err), "删除结果未确认") {
					t.Errorf("deadline lost the partial move: %v", err)
				}
			}
			if !committed.Load() || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("did not reach a committed request deadline: committed=%v err=%v", committed.Load(), err)
			}
			dav.mu.Lock()
			defer dav.mu.Unlock()
			if dav.files["/dav/assets/result.txt"] != "original" {
				t.Fatal("ambiguous commit was rolled back")
			}
			attempts := 0
			for _, call := range dav.calls {
				if strings.HasPrefix(call, phase+" ") {
					attempts++
				}
				if phase == "MOVE" && strings.HasPrefix(call, "DELETE ") {
					t.Fatal("uncertain publication performed cleanup", call)
				}
			}
			if attempts != 1 {
				t.Fatal("uncertain mutation retried", attempts)
			}
		})
	}
}

func TestRemoteMoveChecksAuthorityAfterDelete(t *testing.T) {
	b, dav := newConditionalDAV(t, "webdav")
	dav.files["/dav/assets/source.txt"] = "original"
	var revoked atomic.Bool
	denied := errors.New("caller revoked")
	dav.before = func(r *http.Request) {
		if r.Method == http.MethodDelete {
			revoked.Store(true)
		}
	}
	ctx := WithFileAuthorization(t.Context(), func(context.Context) error {
		if revoked.Load() {
			return denied
		}
		return nil
	})
	s, _, _, _ := storageFixture(t)
	t.Cleanup(s.Close)
	s.factory = func(Profile) (Backend, error) { return b, nil }
	err := s.RemoteAction(ctx, "primary", "assets/source.txt", "primary", "assets/result.txt", "move", s.settings.Version)
	if !errors.Is(err, denied) || !revoked.Load() {
		t.Fatal("completed remote delete hid caller revocation", err)
	}
	var partial *MoveIncompleteError
	if errors.As(err, &partial) {
		t.Fatal("revocation did not take precedence")
	}
	reader, _, err := b.Open(t.Context(), "assets/result.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(data, []byte("original")) {
		t.Fatal("revocation destroyed the completed copy", err)
	}
}
