package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/media"
	"newpress.local/newpress/internal/mediausage"
)

type profileCommitUsers struct {
	*auth.FileUserStore
	path      string
	target    int64
	remaining int
	afterGet  func()
}

func TestProfileSessionLookupCancellationAborts(t *testing.T) {
	for _, phase := range []struct {
		name string
		get  int
	}{{"entry", 1}, {"body", 2}, {"commit", 3}} {
		t.Run(phase.name, func(t *testing.T) {
			s, handler, manager, _, sessions, _, owner := newProfileCommitServer(t)
			user, cookie, actor := createAndLoginTestUser(t, manager, owner, "profile-cancel-reader", "profile-cancel@example.test", "Cancel before", "subscriber")
			user, err := manager.GetUser(t.Context(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			request := profileAuthorityRequest(t, "profile", cookie, actor, user)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request = request.WithContext(ctx)
			sessions.gets = 0
			changed := false
			sessions.beforeGet = func(get int) {
				if get == phase.get {
					sessions.beforeGet = nil
					changed = true
					cancel()
				}
			}
			response, aborted := serveWriteAuthorityRequest(t, handler, request)
			actual, err := manager.GetUser(t.Context(), user.ID)
			if !changed || !aborted || response.Body.Len() != 0 || response.Header().Get("Set-Cookie") != "" || err != nil || !reflect.DeepEqual(user, actual) || s.media.Snapshot().Count != 0 {
				t.Fatalf("cancelled session lookup was not aborted cleanly: phase=%s changed=%v aborted=%v status=%d bytes=%d error=%v", phase.name, changed, aborted, response.Code, response.Body.Len(), err)
			}
			beforeGets := sessions.gets
			retry := profileAuthorityRequest(t, "profile", cookie, actor, user)
			response, aborted = serveWriteAuthorityRequest(t, handler, retry)
			if aborted || response.Code != http.StatusOK || sessions.gets-beforeGets != 3 {
				t.Fatalf("cancellation invalidated a valid session or leaked the media lease: status=%d aborted=%v gets=%d", response.Code, aborted, sessions.gets-beforeGets)
			}
		})
	}
}

func TestProfileCommitRechecksAfterMediaLease(t *testing.T) {
	for _, change := range []string{"logout", "logout-with-fallback", "suspension", "outage", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			s, handler, manager, users, sessions, ownerCookie, owner := newProfileCommitServer(t)
			user, cookie, actor := createAndLoginTestUser(t, manager, owner, "profile-lease-reader", "profile-lease@example.test", "Lease before", "subscriber")
			user, err := manager.GetUser(t.Context(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			sentinel, err := s.media.Upload(t.Context(), bytes.NewReader(httpTestPNG(t, 12, 12)), media.UploadInput{Filename: "lease-sentinel.png", Title: "Lease sentinel"}, media.MaxAvatarBytes)
			if err != nil {
				t.Fatal(err)
			}
			entered, unlock := make(chan struct{}), make(chan struct{})
			const blockerError = "profile lease blocker"
			s.mediaUsage.SetFeatures(func(ctx context.Context, item media.Item) ([]mediausage.Reference, error) {
				if item.ID == sentinel.ID {
					close(entered)
					select {
					case <-unlock:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					return nil, errors.New(blockerError)
				}
				return nil, nil
			})
			blockerCtx, stopBlocker := context.WithTimeout(t.Context(), 10*time.Second)
			defer stopBlocker()
			blockerDone := make(chan error, 1)
			go func() { blockerDone <- s.mediaUsage.Trash(blockerCtx, sentinel.ID, sentinel.Version) }()
			select {
			case <-entered:
			case <-blockerCtx.Done():
				t.Fatal("media gate fixture did not acquire the exclusive lease")
			}
			beforeMedia := s.media.Snapshot()
			request := profileAuthorityRequest(t, "profile", cookie, actor, user)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request = request.WithContext(ctx)
			if change == "logout-with-fallback" {
				request.AddCookie(ownerCookie)
			}
			readReady := make(chan struct{})
			request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: func() {
				users.target, users.remaining = user.ID, 2
				users.afterGet = func() { close(readReady) }
			}}
			type outcome struct {
				response *httptest.ResponseRecorder
				aborted  bool
			}
			finished := make(chan outcome, 1)
			go func() {
				response, aborted := serveWriteAuthorityRequest(t, handler, request)
				finished <- outcome{response, aborted}
			}()
			select {
			case <-readReady:
			case <-blockerCtx.Done():
				t.Fatal("profile request did not finish its business lookup")
			}
			switch change {
			case "logout", "logout-with-fallback":
				if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
					t.Fatal(err)
				}
			case "suspension":
				user, err = manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}})
				if err != nil {
					t.Fatal(err)
				}
			case "outage":
				sessions.getErr = errors.New("private blocked profile session failure")
			case "cancel":
				cancel()
			}
			close(unlock)
			if err := <-blockerDone; err == nil || !strings.Contains(err.Error(), blockerError) {
				t.Fatalf("media blocker mutated the sentinel: %v", err)
			}
			var result outcome
			select {
			case result = <-finished:
			case <-blockerCtx.Done():
				t.Fatal("profile commit did not release or finish its media lease")
			}
			actual, err := manager.GetUser(t.Context(), user.ID)
			if err != nil || !reflect.DeepEqual(beforeMedia, s.media.Snapshot()) {
				t.Fatalf("media lease fixture changed storage: %v", err)
			}
			if change == "allowed" {
				if result.aborted || result.response.Code != http.StatusOK || actual.Version != user.Version+1 || actual.DisplayName != "Profile after" {
					t.Fatal("valid profile commit failed after the media lease was released")
				}
				return
			}
			if !reflect.DeepEqual(user, actual) {
				t.Fatal("revoked profile update committed after the media lease wait")
			}
			if change == "cancel" {
				if !result.aborted || result.response.Body.Len() != 0 {
					t.Fatal("cancelled lease waiter did not abort")
				}
			} else {
				want := http.StatusUnauthorized
				if change == "outage" {
					want = http.StatusServiceUnavailable
				}
				if result.aborted || result.response.Code != want {
					t.Fatalf("unexpected lease waiter response: status=%d want=%d aborted=%v", result.response.Code, want, result.aborted)
				}
			}
		})
	}
}

func TestAvatarCommitFailureCleansOnlyUnreferencedNewUpload(t *testing.T) {
	for _, sharing := range []string{"new", "deduplicated", "referenced-during-upload"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "outage", "cancel", "allowed"} {
			t.Run(sharing+"/"+change, func(t *testing.T) {
				s, handler, manager, _, sessions, ownerCookie, owner := newProfileCommitServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "avatar-commit-reader", "avatar-commit@example.test", "Avatar before", "subscriber")
				user, err := manager.GetUser(t.Context(), user.ID)
				if err != nil {
					t.Fatal(err)
				}
				var seeded media.Item
				if sharing == "deduplicated" {
					prepared, err := media.PrepareAvatar(bytes.NewReader(httpTestPNG(t, 32, 20)))
					if err != nil {
						t.Fatal(err)
					}
					seeded, err = s.media.Upload(t.Context(), prepared, media.UploadInput{UploadSource: "avatar", Filename: "avatar.jpg", Title: "Existing shared avatar", UploadedBy: "profile:" + fmt.Sprint(owner.UserID)}, media.MaxAvatarBytes)
					if err != nil {
						t.Fatal(err)
					}
				}
				request := profileAuthorityRequest(t, "avatar", cookie, actor, user)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				request = request.WithContext(context.WithValue(ctx, profileCleanupContextKey{}, "cleanup-values-preserved"))
				if change == "logout-with-fallback" {
					request.AddCookie(ownerCookie)
				}
				sessions.gets = 0
				changed := false
				var uploaded media.Item
				cleanupScans := 0
				s.mediaUsage.SetFeatures(func(ctx context.Context, _ media.Item) ([]mediausage.Reference, error) {
					cleanupScans++
					deadline, ok := ctx.Deadline()
					if ctx.Err() != nil || !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 5*time.Second || ctx.Value(profileCleanupContextKey{}) != "cleanup-values-preserved" {
						t.Fatal("avatar cleanup did not retain request values with a live bounded context")
					}
					return nil, nil
				})
				sessions.beforeGet = func(count int) {
					if count != 4 {
						return
					}
					sessions.beforeGet = nil
					changed = true
					items, err := s.media.List(media.Query{Limit: 10})
					if err != nil || len(items.Items) != 1 {
						t.Fatalf("commit did not follow one completed upload: items=%d error=%v", len(items.Items), err)
					}
					uploaded = items.Items[0]
					if sharing == "deduplicated" && uploaded.ID != seeded.ID {
						t.Fatal("fixture did not deduplicate the prepared avatar")
					}
					if sharing == "referenced-during-upload" {
						peer, err := manager.GetUser(t.Context(), owner.UserID)
						if err != nil {
							t.Fatal(err)
						}
						if _, err := manager.UpdateProfile(t.Context(), owner, peer.Version, auth.ProfileInput{DisplayName: peer.DisplayName, Locale: peer.Locale, Bio: peer.Bio, AvatarMediaID: uploaded.ID}); err != nil {
							t.Fatal(err)
						}
					}
					switch change {
					case "logout", "logout-with-fallback":
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					case "suspension":
						user, err = manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}})
						if err != nil {
							t.Fatal(err)
						}
					case "outage":
						sessions.getErr = errors.New("private uploaded avatar session failure")
					case "cancel":
						cancel()
					}
				}
				response, aborted := serveWriteAuthorityRequest(t, handler, request)
				actual, err := manager.GetUser(t.Context(), user.ID)
				if err != nil || !changed || sessions.gets != 4 {
					t.Fatalf("final commit check fixture not reached: changed=%v gets=%d error=%v", changed, sessions.gets, err)
				}
				if change == "allowed" {
					if aborted || response.Code != http.StatusOK || actual.AvatarMediaID != uploaded.ID || actual.Version != user.Version+1 || s.media.Snapshot().Count != 1 || cleanupScans != 0 {
						t.Fatalf("authorized avatar commit failed: status=%d aborted=%v", response.Code, aborted)
					}
					return
				}
				if !reflect.DeepEqual(user, actual) {
					t.Fatal("rejected avatar commit changed the user profile")
				}
				if sharing == "new" {
					if _, err := s.media.Get(uploaded.ID); !errors.Is(err, media.ErrNotFound) || s.media.Snapshot().Count != 0 || cleanupScans != 2 {
						t.Fatalf("rejected new avatar was not cleaned: error=%v count=%d", err, s.media.Snapshot().Count)
					}
				} else if current, err := s.media.Get(uploaded.ID); err != nil || !reflect.DeepEqual(current, uploaded) || s.media.Snapshot().Count != 1 {
					t.Fatal("rejected commit deleted or changed a preexisting/shared avatar")
				}
				if sharing == "deduplicated" && cleanupScans != 0 || sharing == "referenced-during-upload" && cleanupScans != 1 {
					t.Fatalf("unexpected compensating cleanup scans: sharing=%s count=%d", sharing, cleanupScans)
				}
				if sharing == "referenced-during-upload" {
					peer, err := manager.GetUser(t.Context(), owner.UserID)
					if err != nil || peer.AvatarMediaID != uploaded.ID {
						t.Fatal("cleanup damaged the concurrent avatar reference")
					}
				}
				if change == "cancel" {
					if !aborted || response.Body.Len() != 0 {
						t.Fatalf("cancelled final session check did not abort: status=%d aborted=%v bytes=%d", response.Code, aborted, response.Body.Len())
					}
				} else {
					want := http.StatusUnauthorized
					if change == "outage" {
						want = http.StatusServiceUnavailable
						if response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || strings.Contains(response.Body.String(), "private uploaded avatar") {
							t.Fatal("avatar commit outage was not recoverable")
						}
					}
					if aborted || response.Code != want {
						t.Fatalf("unexpected avatar rejection: status=%d want=%d aborted=%v", response.Code, want, aborted)
					}
				}
			})
		}
	}
}

type profileCleanupContextKey struct{}

func (s *profileCommitUsers) GetUser(ctx context.Context, id int64) (auth.User, error) {
	u, err := s.FileUserStore.GetUser(ctx, id)
	if err == nil && id == s.target && s.afterGet != nil {
		s.remaining--
		if s.remaining == 0 {
			after := s.afterGet
			s.afterGet = nil
			after()
		}
	}
	return u, err
}

type profileCommitSessions struct {
	auth.SessionStore
	gets       int
	touches    int
	getErr     error
	beforeGet  func(int)
	afterTouch func(int)
}

func (s *profileCommitSessions) Get(ctx context.Context, key string) (auth.SessionRecord, error) {
	s.gets++
	if s.beforeGet != nil {
		s.beforeGet(s.gets)
	}
	if s.getErr != nil {
		return auth.SessionRecord{}, s.getErr
	}
	return s.SessionStore.Get(ctx, key)
}

func (s *profileCommitSessions) Touch(ctx context.Context, key string, now time.Time, idleTTL time.Duration) error {
	err := s.SessionStore.Touch(ctx, key, now, idleTTL)
	s.touches++
	if err == nil && s.afterTouch != nil {
		s.afterTouch(s.touches)
	}
	return err
}

func TestAvatarCommitRechecksAfterUploadAdmission(t *testing.T) {
	for _, change := range []string{"logout", "logout-with-fallback", "suspension", "outage", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			s, handler, manager, users, sessions, ownerCookie, owner := newProfileCommitServer(t)
			user, cookie, actor := createAndLoginTestUser(t, manager, owner, "avatar-admission-reader", "avatar-admission@example.test", "Admission before", "subscriber")
			user, err := manager.GetUser(t.Context(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			request := profileAuthorityRequest(t, "avatar", cookie, actor, user)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request = request.WithContext(ctx)
			if change == "logout-with-fallback" {
				request.AddCookie(ownerCookie)
			}
			sessions.gets, sessions.touches = 0, 0
			changed := false
			sessions.afterTouch = func(count int) {
				if count != 3 {
					return
				}
				sessions.afterTouch = nil
				changed = true
				if s.media.Snapshot().Count != 0 {
					t.Fatal("upload admission fixture already created an avatar")
				}
				switch change {
				case "logout", "logout-with-fallback":
					if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
						t.Fatal(err)
					}
				case "suspension":
					user, err = manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}})
					if err != nil {
						t.Fatal(err)
					}
				case "outage":
					sessions.getErr = errors.New("private avatar admission session failure")
				case "cancel":
					cancel()
				}
			}
			response, aborted := serveWriteAuthorityRequest(t, handler, request)
			actual, err := manager.GetUser(t.Context(), user.ID)
			if err != nil || !changed {
				t.Fatalf("upload admission fixture did not run: changed=%v error=%v", changed, err)
			}
			reloaded, err := auth.NewFileUserStore(users.path)
			if err != nil {
				t.Fatal(err)
			}
			persisted, err := reloaded.GetUser(t.Context(), user.ID)
			if err != nil || !reflect.DeepEqual(actual, persisted) {
				t.Fatalf("avatar commit disagrees with persisted user: %v", err)
			}
			if change == "allowed" {
				if aborted || response.Code != http.StatusOK || actual.AvatarMediaID <= 0 || actual.Version != user.Version+1 || s.media.Snapshot().Count != 1 {
					t.Fatal("valid avatar upload admission was rejected")
				}
				return
			}
			if !reflect.DeepEqual(user, actual) || s.media.Snapshot().Count != 0 {
				t.Fatalf("revocation after avatar admission persisted a mutation: status=%d user_changed=%v media_count=%d", response.Code, !reflect.DeepEqual(user, actual), s.media.Snapshot().Count)
			}
			if change == "cancel" {
				if !aborted || response.Body.Len() != 0 {
					t.Fatal("cancelled avatar upload admission did not abort")
				}
			} else {
				want := http.StatusUnauthorized
				if change == "outage" {
					want = http.StatusServiceUnavailable
					if response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || strings.Contains(response.Body.String(), "private avatar admission") {
						t.Fatal("avatar admission outage was not recoverable")
					}
				}
				if aborted || response.Code != want {
					t.Fatalf("unexpected avatar admission failure: status=%d want=%d aborted=%v", response.Code, want, aborted)
				}
			}
		})
	}
}

func newProfileCommitServer(t *testing.T) (*Server, http.Handler, *auth.Manager, *profileCommitUsers, *profileCommitSessions, *http.Cookie, auth.Principal) {
	t.Helper()
	s, _, _, _, _, _ := newPersistentAdminTestServer(t)
	userPath := filepath.Join(t.TempDir(), "users.json")
	fileUsers, err := auth.NewFileUserStore(userPath)
	if err != nil {
		t.Fatal(err)
	}
	users := &profileCommitUsers{FileUserStore: fileUsers, path: userPath}
	sessions := &profileCommitSessions{SessionStore: auth.NewMemorySessionStore()}
	const password = "Profile commit fixture password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: hash, Users: users, Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	token, owner, err := manager.AuthenticateContext(t.Context(), "profile-commit-owner", "owner", password)
	if err != nil {
		t.Fatal(err)
	}
	s.auth = manager
	s.mediaUsage.SetProfiles(manager)
	return s, s.routes(), manager, users, sessions, &http.Cookie{Name: auth.CookieName, Value: token}, owner
}

func TestProfileWritesRecheckAfterUserLookup(t *testing.T) {
	for _, operation := range []string{"profile", "avatar"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "outage", "cancel", "allowed"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				s, handler, manager, users, sessions, ownerCookie, owner := newProfileCommitServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "profile-commit-reader", "profile-commit@example.test", "Profile before", "subscriber")
				user, err := manager.GetUser(t.Context(), user.ID)
				if err != nil {
					t.Fatal(err)
				}
				request := profileAuthorityRequest(t, operation, cookie, actor, user)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				request = request.WithContext(ctx)
				if change == "logout-with-fallback" {
					request.AddCookie(ownerCookie)
				}
				beforeMedia := s.media.Snapshot()
				changed := false
				request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: func() {
					// The first lookup resolves the post-body session. The second
					// is the separate business read in the profile handler.
					users.target, users.remaining = user.ID, 2
					users.afterGet = func() {
						changed = true
						switch change {
						case "logout", "logout-with-fallback":
							if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
								t.Fatal(err)
							}
						case "suspension":
							user, err = manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}})
							if err != nil {
								t.Fatal(err)
							}
						case "outage":
							sessions.getErr = errors.New("private profile commit session failure")
						case "cancel":
							cancel()
						}
					}
				}}
				response, aborted := serveWriteAuthorityRequest(t, handler, request)
				actual, err := manager.GetUser(t.Context(), user.ID)
				if err != nil || !changed {
					t.Fatalf("business lookup fixture did not run: changed=%v error=%v", changed, err)
				}
				reloaded, err := auth.NewFileUserStore(users.path)
				if err != nil {
					t.Fatal(err)
				}
				persisted, err := reloaded.GetUser(t.Context(), user.ID)
				if err != nil || !reflect.DeepEqual(actual, persisted) {
					t.Fatalf("profile readback disagrees with persisted user data: %v", err)
				}
				if change == "allowed" {
					if aborted || response.Code != http.StatusOK || actual.Version != user.Version+1 || operation == "profile" && (actual.DisplayName != "Profile after" || actual.Bio != "Updated profile") || operation == "avatar" && actual.AvatarMediaID <= 0 {
						t.Fatalf("authorized profile update failed: status=%d aborted=%v", response.Code, aborted)
					}
					return
				}
				if !reflect.DeepEqual(user, actual) || !reflect.DeepEqual(beforeMedia, s.media.Snapshot()) {
					t.Fatalf("authority changed during user lookup but mutation persisted: status=%d user_changed=%v media_changed=%v", response.Code, !reflect.DeepEqual(user, actual), !reflect.DeepEqual(beforeMedia, s.media.Snapshot()))
				}
				if change == "cancel" {
					if !aborted || response.Body.Len() != 0 {
						t.Fatal("cancelled profile commit did not abort before output")
					}
					return
				}
				want := http.StatusUnauthorized
				if change == "outage" {
					want = http.StatusServiceUnavailable
					if response.Header().Get("Set-Cookie") != "" || response.Header().Get("Retry-After") != "5" || strings.Contains(response.Body.String(), "private profile commit") {
						t.Fatal("profile commit outage did not preserve session recovery")
					}
				}
				if aborted || response.Code != want {
					t.Fatalf("unexpected failed profile commit response: status=%d want=%d aborted=%v", response.Code, want, aborted)
				}
			})
		}
	}
}
