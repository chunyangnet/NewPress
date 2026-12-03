package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"newpress.local/newpress/internal/verification"
)

func verificationSettingsRequest(t *testing.T, f *invitationAuthorityFixture, method string, input verification.Settings) *http.Request {
	t.Helper()
	return verificationSettingsBodyRequest(f, method, currencyJSON(t, input))
}

func verificationSettingsBodyRequest(f *invitationAuthorityFixture, method, body string) *http.Request {
	r := httptest.NewRequest(method, "https://example.test/api/v1/admin/verification/settings", strings.NewReader(body))
	for name, value := range authenticatedAPIHeaders(f.actor) {
		r.Header.Set(name, value)
	}
	r.AddCookie(f.cookie)
	return r
}

func TestVerificationSettingsBodyAuthority(t *testing.T) {
	for _, change := range []string{"logout", "logout-fallback", "logout-same-user-fallback", "suspension", "permission", "outage", "cancel", "allowed"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			f := newInvitationAuthorityFixture(t, "issue")
			path := filepath.Join(t.TempDir(), "verification.json")
			store, err := verification.NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			seed := store.Snapshot()
			seed.Enabled = true
			seed.Providers = []verification.Provider{{ID: "turnstile", SiteKey: "PRIVATE-VERIFY-SITE", Secret: "PRIVATE-VERIFY-SECRET"}}
			if _, err = store.Save(seed); err != nil {
				t.Fatal(err)
			}
			f.s.SetVerification(store)
			before := store.Snapshot()
			disk, _ := os.ReadFile(path)
			input := before
			input.Enabled = false
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := verificationSettingsRequest(t, f, http.MethodPost, input).WithContext(ctx)
			if change == "logout-fallback" {
				r.AddCookie(f.fallback)
			}
			if change == "logout-same-user-fallback" {
				token, _, err := f.m.AuthenticateContext(t.Context(), "verify-fallback", f.user.Username, "Account password for invitation-admin 2026")
				if err != nil {
					t.Fatal(err)
				}
				r.AddCookie(&http.Cookie{Name: f.cookie.Name, Value: token})
			}
			reached := false
			r.Body = &mediaAuthorityBody{ReadCloser: r.Body, onRead: func() { reached = true; f.change(t, change, cancel) }}
			w, aborted := serveWriteAuthorityRequest(t, f.h, r)
			if !reached {
				t.Fatal("body boundary missing")
			}
			if change == "allowed" {
				if aborted || w.Code != http.StatusOK || store.Snapshot().Enabled {
					t.Fatal("allowed save failed", aborted, w.Code)
				}
			} else {
				if change == "cancel" {
					if !aborted || w.Body.Len() != 0 {
						t.Error("canceled save returned body", aborted, w.Code)
					}
				} else {
					want := http.StatusUnauthorized
					if change == "permission" {
						want = http.StatusForbidden
					}
					if change == "outage" {
						want = http.StatusServiceUnavailable
					}
					if aborted || w.Code != want {
						t.Error("revoked settings save accepted", aborted, w.Code, want)
					}
				}
				current, _ := os.ReadFile(path)
				if !bytes.Equal(disk, current) || !reflect.DeepEqual(before, store.Snapshot()) {
					t.Error("revoked request changed verification settings")
				}
				if strings.Contains(w.Body.String(), "PRIVATE-VERIFY") || strings.Contains(w.Body.String(), "private invitation session") {
					t.Error("private settings or driver detail leaked")
				}
			}
			if w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "no-store" {
				t.Error("failure/cache handling changed")
			}
			reopened, err := verification.NewStore(path)
			if err != nil || !reflect.DeepEqual(reopened.Snapshot(), store.Snapshot()) {
				t.Fatal("reopen mismatch", err)
			}
		})
	}
}

func TestVerificationSettingsHTTPRejectsUnrestartableJSON(t *testing.T) {
	f := newInvitationAuthorityFixture(t, "issue")
	path := filepath.Join(t.TempDir(), "verification.json")
	store, err := verification.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	seed := store.Snapshot()
	seed.Providers = []verification.Provider{{ID: "turnstile", SiteKey: "working-site", Secret: "working-secret"}}
	if _, err = store.Save(seed); err != nil {
		t.Fatal(err)
	}
	f.s.SetVerification(store)
	before := store.Snapshot()
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	input := before
	input.Providers = make([]verification.Provider, 0, 6)
	largeUnescapedValue := strings.Repeat("<", 2048)
	for _, id := range []string{"geetest", "tencent", "turnstile", "hcaptcha", "recaptcha_v2", "recaptcha_v3"} {
		p := verification.Provider{ID: id, SiteKey: largeUnescapedValue, Secret: largeUnescapedValue, SecretID: largeUnescapedValue, APISecret: largeUnescapedValue}
		if id == "tencent" {
			p.SiteKey = "12345"
		}
		input.Providers = append(input.Providers, p)
	}
	body := strings.ReplaceAll(currencyJSON(t, input), `\u003c`, "<")
	if len(body) >= 64<<10 || !strings.Contains(body, "<") || strings.Contains(body, `\u003c`) {
		t.Fatalf("fixture must be a compact request with unescaped HTML characters, got %d bytes", len(body))
	}
	r := verificationSettingsBodyRequest(f, http.MethodPost, body)
	w, aborted := serveWriteAuthorityRequest(t, f.h, r)
	if aborted || w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "verification.settings_invalid") {
		t.Fatalf("unrestartable settings were not rejected cleanly: aborted=%v status=%d body=%s", aborted, w.Code, w.Body.String())
	}
	currentDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(disk, currentDisk) || !reflect.DeepEqual(before, store.Snapshot()) {
		t.Fatal("rejected request changed the working configuration")
	}
	reopened, err := verification.NewStore(path)
	if err != nil || !reflect.DeepEqual(reopened.Snapshot(), before) {
		t.Fatalf("previous configuration no longer reopens: %v", err)
	}
}

func TestVerificationSettingsPrivateOutput(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, change := range []string{"logout", "permission", "outage", "cancel", "allowed"} {
			t.Run(method+"/"+change, func(t *testing.T) {
				t.Parallel()
				f := newInvitationAuthorityFixture(t, "issue")
				store := f.s.verification.Store
				input := store.Snapshot()
				input.Providers = []verification.Provider{{ID: "turnstile", SiteKey: "PRIVATE-VERIFY-SITE", Secret: "PRIVATE-VERIFY-SECRET"}}
				if _, err := store.Save(input); err != nil {
					t.Fatal(err)
				}
				before := store.Snapshot()
				input = before
				input.Enabled = true
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := verificationSettingsRequest(t, f, method, input).WithContext(ctx)
				reached := false
				w := httptest.NewRecorder()
				writer := &mediaWorkHeaderWriter{ResponseWriter: w, after: func() { reached = true; f.change(t, change, cancel) }}
				aborted := serveAIGenerationBoundary(f.h, writer, r)
				if !reached || w.Code != http.StatusOK {
					t.Fatal("success header boundary missing", reached, w.Code)
				}
				if change == "allowed" {
					if aborted || !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Body.String(), "PRIVATE-VERIFY-SITE") {
						t.Error("allowed output missing")
					}
				} else if !aborted || w.Body.Len() != 0 {
					t.Error("revoked response body completed", aborted, w.Body.Len())
				}
				if strings.Contains(w.Body.String(), "PRIVATE-VERIFY-SECRET") {
					t.Error("credential secret leaked")
				}
				after := store.Snapshot()
				if method == http.MethodPost {
					if !after.Enabled || after.Revision == before.Revision {
						t.Error("completed save lost")
					}
				} else if !reflect.DeepEqual(before, after) {
					t.Error("GET changed settings")
				}
			})
		}
	}
}

func TestVerificationSettingsStorageFailurePrivacy(t *testing.T) {
	f := newInvitationAuthorityFixture(t, "issue")
	parent := filepath.Join(t.TempDir(), "PRIVATE-VERIFY-STORAGE")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := verification.NewStore(filepath.Join(parent, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, []byte("block directory"), 0600); err != nil {
		t.Fatal(err)
	}
	f.s.SetVerification(store)
	before := store.Snapshot()
	input := before
	input.Enabled = true
	w, aborted := serveWriteAuthorityRequest(t, f.h, verificationSettingsRequest(t, f, http.MethodPost, input))
	if aborted || w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "verification.settings_unavailable") {
		t.Error("storage failure misclassified", aborted, w.Code)
	}
	if strings.Contains(w.Body.String(), "PRIVATE-VERIFY-STORAGE") || strings.Contains(w.Body.String(), parent) {
		t.Error("filesystem path exposed")
	}
	if !reflect.DeepEqual(before, store.Snapshot()) {
		t.Error("failed storage published settings")
	}
}
