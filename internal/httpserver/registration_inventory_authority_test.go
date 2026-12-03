package httpserver

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
)

type registrationInventoryUsers struct {
	*invitationAuthorityUsers
	beforeMutation, afterMutation, afterInventory func()
}

func (s *registrationInventoryUsers) ListRegistrationCodes(ctx context.Context) ([]auth.RegistrationCode, error) {
	items, err := s.FileUserStore.ListRegistrationCodes(ctx)
	if s.afterInventory != nil {
		fn := s.afterInventory
		s.afterInventory = nil
		fn()
	}
	return items, err
}
func (s *registrationInventoryUsers) MutateRegistrationCodes(ctx context.Context, input auth.RegistrationCodeMutation, actor string, now time.Time) ([]auth.RegistrationCode, error) {
	if s.beforeMutation != nil {
		fn := s.beforeMutation
		s.beforeMutation = nil
		fn()
	}
	items, err := s.FileUserStore.MutateRegistrationCodes(ctx, input, actor, now)
	if err == nil && s.afterMutation != nil {
		fn := s.afterMutation
		s.afterMutation = nil
		fn()
	}
	return items, err
}

type registrationInventoryFixture struct {
	*invitationAuthorityFixture
	store *registrationInventoryUsers
	code  auth.RegistrationCode
}

func newRegistrationInventoryFixture(t *testing.T) *registrationInventoryFixture {
	t.Helper()
	f := &registrationInventoryFixture{invitationAuthorityFixture: newInvitationAuthorityFixture(t, "issue")}
	f.store = &registrationInventoryUsers{invitationAuthorityUsers: f.users}
	m, err := auth.NewWithContext(t.Context(), auth.Config{Users: f.store, Sessions: f.sessions})
	if err != nil {
		t.Fatal(err)
	}
	f.m, f.s.auth = m, m
	items, err := m.MutateRegistrationCodes(t.Context(), auth.RegistrationCodeMutation{Action: "create", Codes: []string{"INVENTORY-PRIVATE"}, Rules: auth.RegistrationCodeRules{Enabled: true, MaxUses: 3}}, f.owner.Username)
	if err != nil {
		t.Fatal(err)
	}
	f.code = items[0]
	f.h = f.s.routes()
	return f
}

func (f *registrationInventoryFixture) request(t *testing.T, operation string) *http.Request {
	t.Helper()
	path, method := "/api/v1/admin/registration-codes", http.MethodPost
	input := auth.RegistrationCodeMutation{Action: operation, Rules: auth.RegistrationCodeRules{Enabled: true, MaxUses: 2}}
	switch operation {
	case "create":
		input.Codes = []string{"INVENTORY-ADDED"}
	case "generate":
		input.Generator = auth.RegistrationCodeGenerator{Count: 2, Prefix: "INVENTORY-", Length: 12, Charset: "friendly", Group: 4}
	case "update", "delete":
		input.Targets = []auth.RegistrationCodeTarget{{ID: f.code.ID, Version: f.code.Version}}
		if operation == "update" {
			note := "updated inventory note"
			input.Patch.Note = &note
		}
	case "list":
		method = http.MethodGet
	case "check":
		path, method = "/api/v1/admin/access/check", http.MethodGet
	}
	r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(currencyJSON(t, input)))
	for name, value := range authenticatedAPIHeaders(f.actor) {
		r.Header.Set(name, value)
	}
	r.AddCookie(f.cookie)
	return r
}

func TestRegistrationInventoryAuthorityBoundaries(t *testing.T) {
	for _, operation := range []string{"create", "generate", "update", "delete", "list", "check"} {
		for _, boundary := range []string{"body", "store", "output"} {
			read := operation == "list" || operation == "check"
			if read && boundary != "store" {
				continue
			}
			for _, change := range []string{"logout", "logout-fallback", "logout-same-user-fallback", "suspension", "permission", "outage", "cancel", "allowed"} {
				if boundary == "output" && change != "logout" && change != "outage" && change != "allowed" {
					continue
				}
				t.Run(operation+"/"+boundary+"/"+change, func(t *testing.T) {
					f := newRegistrationInventoryFixture(t)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					r := f.request(t, operation).WithContext(ctx)
					if change == "logout-fallback" {
						r.AddCookie(f.fallback)
					}
					if change == "logout-same-user-fallback" {
						token, _, err := f.m.AuthenticateContext(t.Context(), "inventory-fallback", f.user.Username, "Account password for invitation-admin 2026")
						if err != nil {
							t.Fatal(err)
						}
						r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
					}
					var beforeFile, beforeAudit []byte
					reached := false
					changeNow := func() {
						reached = true
						f.change(t, change, cancel)
						beforeFile, _ = os.ReadFile(f.userPath)
						beforeAudit, _ = os.ReadFile(f.journal)
					}
					if read {
						f.store.afterInventory = changeNow
					} else if boundary == "body" {
						r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: changeNow}
					} else if boundary == "store" {
						f.store.beforeMutation = changeNow
					} else {
						f.store.afterMutation = changeNow
					}
					response, aborted := serveWriteAuthorityRequest(t, f.h, r)
					if !reached {
						t.Fatal("controlled inventory boundary not reached")
					}
					allowed := change == "allowed"
					if allowed {
						if aborted || response.Code != http.StatusOK {
							t.Fatalf("authorized operation rejected: status=%d aborted=%v", response.Code, aborted)
						}
					} else {
						if change == "cancel" {
							if !aborted || response.Body.Len() != 0 {
								t.Error("canceled request did not abort silently")
							}
						} else {
							want := http.StatusUnauthorized
							if change == "permission" {
								want = http.StatusForbidden
							}
							if change == "outage" {
								want = http.StatusServiceUnavailable
							}
							if aborted || response.Code != want {
								t.Errorf("status=%d want=%d aborted=%v", response.Code, want, aborted)
							}
						}
						if strings.Contains(response.Body.String(), "INVENTORY-") || strings.Contains(response.Body.String(), f.code.ID) || strings.Contains(response.Body.String(), "private invitation session") {
							t.Error("revoked response exposed inventory or private driver details")
						}
						if response.Header().Get("Set-Cookie") != "" {
							t.Error("failure erased or changed browser cookie")
						}
						if change == "outage" && response.Header().Get("Retry-After") != "5" {
							t.Error("outage did not retain retry guidance")
						}
						afterFile, _ := os.ReadFile(f.userPath)
						afterAudit, _ := os.ReadFile(f.journal)
						if !bytes.Equal(beforeFile, afterFile) || !bytes.Equal(beforeAudit, afterAudit) {
							t.Error("request mutated durable inventory after losing authority")
						}
					}
					current, err := f.store.FileUserStore.ListRegistrationCodes(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if !read && (allowed || boundary == "output") {
						want := 1
						if operation == "create" {
							want = 2
						} else if operation == "generate" {
							want = 3
						} else if operation == "delete" {
							want = 0
						}
						if len(current) != want {
							t.Error("authorized commit lost durable effect", len(current), want)
						}
						if operation == "update" && (len(current) != 1 || current[0].Note != "updated inventory note" || current[0].Version != f.code.Version+1) {
							t.Error("update did not commit")
						}
					} else if !reflect.DeepEqual(current, []auth.RegistrationCode{f.code}) {
						t.Error("denied or read-only request changed codes")
					}
					reopened, err := auth.NewFileUserStore(f.userPath)
					if err != nil {
						t.Fatal(err)
					}
					persisted, err := reopened.ListRegistrationCodes(t.Context())
					if err != nil || !reflect.DeepEqual(current, persisted) {
						t.Fatal("inventory memory differs from disk", err)
					}
				})
			}
		}
	}
}
