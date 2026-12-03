package httpserver

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
	"newpress.local/newpress/internal/auth"
)

type invitationAuthorityUsers struct {
	*auth.FileUserStore
	beforeWrite, afterList func()
}

func (s *invitationAuthorityUsers) waitWrite() {
	if s.beforeWrite != nil {
		fn := s.beforeWrite
		s.beforeWrite = nil
		fn()
	}
}
func (s *invitationAuthorityUsers) IssueAccess(ctx context.Context, token auth.AccessToken, actor string) error {
	s.waitWrite()
	return s.FileUserStore.IssueAccess(ctx, token, actor)
}
func (s *invitationAuthorityUsers) RevokeInvitation(ctx context.Context, hash, actor string, now time.Time) error {
	s.waitWrite()
	return s.FileUserStore.RevokeInvitation(ctx, hash, actor, now)
}
func (s *invitationAuthorityUsers) ListInvitations(ctx context.Context, now time.Time) ([]auth.AccessToken, error) {
	items, err := s.FileUserStore.ListInvitations(ctx, now)
	if s.afterList != nil {
		fn := s.afterList
		s.afterList = nil
		fn()
	}
	return items, err
}

type invitationAuthorityFixture struct {
	s                 *Server
	h                 http.Handler
	m                 *auth.Manager
	users             *invitationAuthorityUsers
	sessions          *observedSessionStore
	mail              *accessMailbox
	owner, actor      auth.Principal
	cookie, fallback  *http.Cookie
	user              auth.User
	token             auth.AccessToken
	userPath, journal string
}

func newInvitationAuthorityFixture(t *testing.T, operation string) *invitationAuthorityFixture {
	t.Helper()
	s, _, _, _, _, _ := newPersistentAdminTestServer(t)
	dir := t.TempDir()
	f := &invitationAuthorityFixture{s: s, userPath: filepath.Join(dir, "users.json"), journal: filepath.Join(dir, "audit.jsonl"), mail: &accessMailbox{}}
	ledger, err := audit.Open(f.journal)
	if err != nil {
		t.Fatal(err)
	}
	store, err := auth.NewFileUserStore(f.userPath, ledger)
	if err != nil {
		t.Fatal(err)
	}
	f.users = &invitationAuthorityUsers{FileUserStore: store}
	f.sessions = &observedSessionStore{SessionStore: auth.NewMemorySessionStore()}
	const password = "Invitation authority owner password 2026"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	f.m, err = auth.NewWithContext(t.Context(), auth.Config{Username: "owner", PasswordHash: hash, Users: f.users, Sessions: f.sessions})
	if err != nil {
		t.Fatal(err)
	}
	raw, owner, err := f.m.AuthenticateContext(t.Context(), "invitation-owner", "owner", password)
	if err != nil {
		t.Fatal(err)
	}
	f.owner, f.fallback = owner, &http.Cookie{Name: auth.CookieName, Value: raw}
	f.user, f.cookie, f.actor = createAndLoginTestUser(t, f.m, owner, "invitation-admin", "invitation-admin@example.test", "Invitation admin", "administrator")
	if operation != "issue" {
		_, f.token, err = f.m.IssueAccess(t.Context(), auth.AccessInvite, "private-invitee@example.test", owner.Username)
		if err != nil {
			t.Fatal(err)
		}
		if operation == "revoke-closed" {
			if err = f.m.RevokeInvitation(t.Context(), f.token.Hash, owner.Username); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.s.auth, f.s.mailSender = f.m, f.mail
	setRegistration(t, s, "invite")
	f.h = s.routes()
	return f
}

func (f *invitationAuthorityFixture) request(t *testing.T, operation string) *http.Request {
	t.Helper()
	method, path, body := http.MethodPost, "/api/v1/admin/invitations", `{"email":"private-invitee@example.test"}`
	if strings.HasPrefix(operation, "revoke") {
		path += "/revoke"
		body = currencyJSON(t, map[string]string{"id": f.token.Hash})
	} else if operation == "list" {
		method, body = http.MethodGet, ""
	}
	r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(body))
	for name, value := range authenticatedAPIHeaders(f.actor) {
		r.Header.Set(name, value)
	}
	r.AddCookie(f.cookie)
	return r
}

func (f *invitationAuthorityFixture) change(t *testing.T, change string, cancel context.CancelFunc) {
	t.Helper()
	var err error
	switch change {
	case "logout", "logout-fallback", "logout-same-user-fallback":
		err = f.m.RevokeSessionContext(t.Context(), f.cookie.Value)
	case "suspension", "permission":
		input := auth.UserInput{Username: f.user.Username, Email: f.user.Email, DisplayName: f.user.DisplayName, Locale: f.user.Locale, Status: auth.UserStatusActive, RoleSlugs: []string{"administrator"}}
		if change == "suspension" {
			input.Status = auth.UserStatusSuspended
		} else {
			input.RoleSlugs = []string{"subscriber"}
		}
		f.user, err = f.m.UpdateUser(t.Context(), f.owner, f.user.ID, f.user.Version, input)
	case "outage":
		f.sessions.getErr = errors.New("private invitation session outage")
	case "cancel":
		cancel()
	case "closed":
		setRegistration(t, f.s, "closed")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestInvitationAuthorityAtRequestBoundaries(t *testing.T) {
	for _, operation := range []string{"issue", "revoke", "revoke-closed", "list"} {
		for _, boundary := range []string{"body", "store"} {
			if operation == "list" && boundary == "body" {
				continue
			}
			for _, change := range []string{"logout", "logout-fallback", "logout-same-user-fallback", "suspension", "permission", "outage", "cancel", "closed", "allowed"} {
				if operation == "list" && change == "closed" {
					continue
				}
				t.Run(operation+"/"+boundary+"/"+change, func(t *testing.T) {
					f := newInvitationAuthorityFixture(t, operation)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := f.request(t, operation).WithContext(ctx)
					if change == "logout-fallback" {
						r.AddCookie(f.fallback)
					}
					if change == "logout-same-user-fallback" {
						raw, _, err := f.m.AuthenticateContext(t.Context(), "invitation-same-user", f.user.Username, "Account password for invitation-admin 2026")
						if err != nil {
							t.Fatal(err)
						}
						r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: raw})
					}
					var beforeFile, beforeAudit []byte
					reached := false
					changeNow := func() {
						reached = true
						f.change(t, change, cancel)
						beforeFile, _ = os.ReadFile(f.userPath)
						beforeAudit, _ = os.ReadFile(f.journal)
					}
					if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: changeNow}
					} else if operation == "list" {
						f.users.afterList = changeNow
					} else {
						f.users.beforeWrite = changeNow
					}
					response, aborted := serveWriteAuthorityRequest(t, f.h, r)
					if !reached {
						t.Fatal("controlled boundary was not reached")
					}
					allowed := change == "allowed" || change == "closed" && operation != "issue"
					if allowed {
						want, mails := 200, 0
						if operation == "issue" {
							want, mails = 201, 1
						}
						if aborted || response.Code != want || len(f.mail.messages) != mails {
							t.Fatalf("allowed request failed: status=%d aborted=%v mail=%d", response.Code, aborted, len(f.mail.messages))
						}
					} else {
						afterFile, _ := os.ReadFile(f.userPath)
						afterAudit, _ := os.ReadFile(f.journal)
						if !bytes.Equal(beforeFile, afterFile) || !bytes.Equal(beforeAudit, afterAudit) || len(f.mail.messages) != 0 {
							t.Error("revoked request changed file/audit or sent mail")
						}
						if strings.Contains(response.Body.String(), "private-invitee") || f.token.Hash != "" && strings.Contains(response.Body.String(), f.token.Hash) {
							t.Error("private invitation metadata disclosed")
						}
						if change == "cancel" {
							if !aborted || response.Body.Len() != 0 {
								t.Error("canceled request did not abort without response")
							}
						} else {
							want := 401
							if change == "permission" {
								want = 403
							}
							if change == "outage" {
								want = 503
							}
							if change == "closed" {
								want = 409
							}
							if aborted || response.Code != want {
								t.Errorf("status=%d want=%d aborted=%v", response.Code, want, aborted)
							}
						}
						if response.Header().Get("Set-Cookie") != "" || strings.Contains(response.Body.String(), "private invitation session") {
							t.Error("authority failure changed cookie or leaked driver details")
						}
						if change == "outage" && response.Header().Get("Retry-After") != "5" {
							t.Error("session outage lost retry guidance")
						}
					}
					current, err := f.users.FileUserStore.ListInvitations(t.Context(), time.Now())
					if err != nil {
						t.Fatal(err)
					}
					reopened, err := auth.NewFileUserStore(f.userPath)
					if err != nil {
						t.Fatal(err)
					}
					persisted, err := reopened.ListInvitations(t.Context(), time.Now())
					if err != nil || !reflect.DeepEqual(current, persisted) {
						t.Fatal("memory/disk invitation state differs", err)
					}
					if allowed {
						if len(current) != 1 || operation == "issue" && current[0].ConsumedAt != nil || strings.HasPrefix(operation, "revoke") && current[0].ConsumedAt == nil {
							t.Error("authorized operation did not have the intended durable result")
						}
					}
				})
			}
		}
	}
}
