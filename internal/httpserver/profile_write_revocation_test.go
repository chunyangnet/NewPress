package httpserver

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
)

func profileAuthorityRequest(t *testing.T, operation string, cookie *http.Cookie, actor auth.Principal, user auth.User) *http.Request {
	t.Helper()
	endpoint := "https://example.test/api/v1/social/profile"
	var request *http.Request
	if operation == "avatar" {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile("file", "avatar.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(httpTestPNG(t, 32, 20)); err != nil {
			t.Fatal(err)
		}
		if err := form.WriteField("version", fmt.Sprint(user.Version)); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		request = httptest.NewRequest(http.MethodPost, endpoint+"/avatar", &body)
		request.Header.Set("Content-Type", form.FormDataContentType())
	} else {
		request = httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(fmt.Sprintf(`{"version":%d,"display_name":"Profile after","locale":"zh-CN","bio":"Updated profile"}`, user.Version)))
		request.Header.Set("Content-Type", "application/json")
	}
	request.AddCookie(cookie)
	request.Header.Set("Origin", "https://example.test")
	request.Header.Set("X-CSRF-Token", actor.CSRFToken)
	t.Cleanup(func() {
		if request.MultipartForm != nil {
			_ = request.MultipartForm.RemoveAll()
		}
	})
	return request
}

func TestProfileWritesRecheckOriginalAuthorityAfterBody(t *testing.T) {
	for _, operation := range []string{"profile", "avatar"} {
		for _, change := range []string{"logout", "logout-with-fallback", "suspension", "cancel", "allowed"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				s, handler, manager, _, ownerCookie, owner := newPersistentAdminTestServer(t)
				user, cookie, actor := createAndLoginTestUser(t, manager, owner, "profile-actor", "profile-actor@example.test", "Profile before", "subscriber")
				user, err := manager.GetUser(t.Context(), user.ID)
				if err != nil {
					t.Fatal(err)
				}
				request := profileAuthorityRequest(t, operation, cookie, actor, user)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				request = request.WithContext(ctx)
				beforeMedia := s.media.Snapshot()
				changed := false
				if change == "logout-with-fallback" {
					request.AddCookie(ownerCookie)
				}
				request.Body = &mediaAuthorityBody{ReadCloser: request.Body, onRead: func() {
					changed = true
					switch change {
					case "cancel":
						cancel()
					case "logout", "logout-with-fallback":
						if err := manager.RevokeSessionContext(t.Context(), cookie.Value); err != nil {
							t.Fatal(err)
						}
					case "suspension":
						updated, err := manager.UpdateUser(t.Context(), owner, user.ID, user.Version, auth.UserInput{Username: user.Username, Email: user.Email, DisplayName: user.DisplayName, Locale: user.Locale, Status: auth.UserStatusSuspended, RoleSlugs: []string{"subscriber"}})
						if err != nil {
							t.Fatal(err)
						}
						user = updated
					}
				}}
				response, aborted := serveWriteAuthorityRequest(t, handler, request)
				updated, err := manager.GetUser(t.Context(), user.ID)
				if err != nil || !changed {
					t.Fatalf("fixture did not reach body boundary: changed=%v error=%v", changed, err)
				}
				if change == "cancel" {
					if !aborted || !reflect.DeepEqual(user, updated) || !reflect.DeepEqual(beforeMedia, s.media.Snapshot()) {
						t.Fatalf("cancelled request was not aborted before profile mutation: aborted=%v", aborted)
					}
					return
				}
				if aborted {
					t.Fatal("live request was unexpectedly aborted")
				}
				if change == "allowed" {
					if response.Code != http.StatusOK || updated.Version <= user.Version || operation == "avatar" && (updated.AvatarMediaID <= 0 || s.media.Snapshot().Count != beforeMedia.Count+1) || operation == "profile" && (updated.DisplayName != "Profile after" || updated.Bio != "Updated profile" || !reflect.DeepEqual(beforeMedia, s.media.Snapshot())) {
						t.Fatalf("authorized profile write failed: %d %s", response.Code, response.Body.String())
					}
					return
				}
				if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "auth.authentication_required") || !reflect.DeepEqual(user, updated) || !reflect.DeepEqual(beforeMedia, s.media.Snapshot()) {
					t.Fatalf("revoked profile request was not stopped before mutation: status=%d user_changed=%v media_changed=%v", response.Code, !reflect.DeepEqual(user, updated), !reflect.DeepEqual(beforeMedia, s.media.Snapshot()))
				}
			})
		}
	}
}
