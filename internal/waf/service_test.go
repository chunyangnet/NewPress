package waf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/plugin"
	"newpress.local/newpress/internal/settingswrite"
)

func newService(t *testing.T) (*Service, *plugin.Manager) {
	t.Helper()
	m := plugin.NewManager(t.TempDir())
	if err := m.InstallBundled(plugin.WAF); err != nil {
		t.Fatal(err)
	}
	s := New(m)
	// Unit tests never disclose fixture addresses to public providers.
	s.geo.client = &http.Client{Transport: geoTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline test") })}
	t.Cleanup(s.Close)
	return s, m
}

func TestLifecycleRatePersistenceAndCleanUninstall(t *testing.T) {
	s, m := newService(t)
	ctx := t.Context()
	req := func(path string) Decision {
		r := httptest.NewRequest("GET", "https://example.test"+path, nil)
		r.Header.Set("X-Request-ID", "waf-test")
		return s.Inspect(r, "203.0.113.1")
	}
	if d := req("/.env"); d.Action != "allow" {
		t.Fatal("disabled installed plugin blocked", d)
	}
	if err := m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	if d := req("/.env"); d.Action != "block" {
		t.Fatal(d)
	}
	status, err := s.Status(ctx)
	if err != nil || len(status.Events) != 1 {
		t.Fatal(status, err)
	}
	config := status.Settings
	config.RatePerMinute = 10
	if _, err = s.Save(ctx, config); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if d := req("/"); d.Action != "allow" {
			t.Fatal(d)
		}
	}
	if d := req("/"); d.RuleID != "rate" || d.Action != "block" {
		t.Fatal(d)
	}
	s.flush()
	other := New(m)
	defer other.Close()
	saved, err := other.Status(ctx)
	if err != nil || len(saved.Events) != 2 || saved.Settings.RatePerMinute != 10 {
		t.Fatal(saved, err)
	}
	if err = m.SetEnabled(plugin.WAF, false); err != nil {
		t.Fatal(err)
	}
	if d := req("/.env"); d.Action != "allow" {
		t.Fatal(d)
	}
	if err = m.Uninstall(plugin.WAF); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Status(ctx); !errors.Is(err, plugin.ErrInactive) {
		t.Fatal(err)
	}
	if err = m.InstallBundled(plugin.WAF); err != nil {
		t.Fatal(err)
	}
	if err = m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	status, err = s.Status(ctx)
	if err != nil || len(status.Events) != 0 || status.Settings.RatePerMinute != 240 {
		t.Fatal("state resurrected", status, err)
	}
}

func TestSaveVersionAndRevokedAuthority(t *testing.T) {
	s, _ := newService(t)
	c := Defaults()
	first, err := s.Save(t.Context(), c)
	if err != nil || first.Version != 2 {
		t.Fatal(first, err)
	}
	if _, err = s.Save(t.Context(), c); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	revoked := errors.New("access revoked")
	ctx := settingswrite.WithAccess(context.Background(), func(context.Context) error { return revoked })
	first.Mode = "observe"
	if _, err = s.Save(ctx, first); !errors.Is(err, revoked) {
		t.Fatal(err)
	}
	status, err := s.Status(t.Context())
	if err != nil || status.Settings.Mode != "block" || status.Settings.Version != 2 {
		t.Fatal(status, err)
	}
	status.Settings.Rules["xss"] = false
	fresh, _ := s.Status(t.Context())
	if !fresh.Settings.Rules["xss"] {
		t.Fatal("caller mutated internal settings")
	}
}

func TestCorruptHistoryDoesNotDisableFirewall(t *testing.T) {
	s, m := newService(t)
	if err := m.WithData(plugin.WAF, false, 0, func(dir string, _ uint64) error {
		return os.WriteFile(filepath.Join(dir, "events.json"), []byte("corrupt"), 0600)
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	if result := s.Inspect(httptest.NewRequest("GET", "http://example.test/.env", nil), "203.0.113.1"); result.Action != "block" {
		t.Fatal(result)
	}
	status, err := s.Status(t.Context())
	if err != nil || status.LastError == "" {
		t.Fatal(status, err)
	}
}

func TestEventBufferIsBoundedAndChronological(t *testing.T) {
	s, m := newService(t)
	if err := m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	for range MaxEvents + 19 {
		s.Inspect(httptest.NewRequest("GET", "http://example.test/.env", nil), "203.0.113.1")
	}
	status, err := s.Status(t.Context())
	if err != nil || len(status.Events) != MaxEvents {
		t.Fatal(len(status.Events), err)
	}
	for i, event := range status.Events {
		if event.ID != uint64(i+20) {
			t.Fatalf("event %d has ID %d", i, event.ID)
		}
	}
	s.flush()
	copy := New(m)
	defer copy.Close()
	saved, err := copy.Status(t.Context())
	if err != nil || saved.Events[0].ID != 20 || saved.Events[MaxEvents-1].ID != MaxEvents+19 {
		t.Fatal("persisted order invalid", err)
	}
}

func TestSaveSettingsCannotBeMutatedThroughCallerReferences(t *testing.T) {
	s, _ := newService(t)
	input := Defaults()
	input.Access = nil
	input.Custom = nil
	result, err := s.Save(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	input.Rules["xss"] = false
	result.Rules["sqli"] = false
	status, err := s.Status(t.Context())
	if err != nil || !status.Settings.Rules["xss"] || !status.Settings.Rules["sqli"] || status.Settings.Access == nil || status.Settings.Custom == nil {
		t.Fatal(status, err)
	}
}

type loadFailureKey struct{}
type loadFailure struct {
	stage string
	err   error
}

// Inject admission failures at the manager boundary while retaining real
// installation, configuration and protection behavior on subsequent requests.
type interruptedLoadStore struct{ *plugin.Manager }

func (m interruptedLoadStore) WithDataContext(ctx context.Context, slug string, enabled bool, generation uint64, fn func(string, uint64) error) error {
	if failure, ok := ctx.Value(loadFailureKey{}).(loadFailure); ok && failure.stage == "data" {
		return failure.err
	}
	return m.Manager.WithDataContext(ctx, slug, enabled, generation, fn)
}

func (m interruptedLoadStore) ActiveContextFor(ctx context.Context, slug string, generation uint64) (context.Context, error) {
	if failure, ok := ctx.Value(loadFailureKey{}).(loadFailure); ok && failure.stage == "lease" {
		return nil, failure.err
	}
	return m.Manager.ActiveContextFor(ctx, slug, generation)
}

func TestInterruptedLoadDoesNotDisableFollowingRequests(t *testing.T) {
	for _, stage := range []string{"data", "lease"} {
		for _, failure := range []error{context.Canceled, context.DeadlineExceeded} {
			for _, cached := range []string{"empty", "missing", "disabled", "enabled"} {
				t.Run(stage+"/"+failure.Error()+"/"+cached, func(t *testing.T) {
					s, m := newService(t)
					s.manager = interruptedLoadStore{m}
					if cached == "missing" {
						if err := m.Uninstall(plugin.WAF); err != nil {
							t.Fatal(err)
						}
						if _, err := s.Status(t.Context()); !errors.Is(err, plugin.ErrInactive) {
							t.Fatal(err)
						}
						if err := m.InstallBundled(plugin.WAF); err != nil {
							t.Fatal(err)
						}
					}
					if cached == "enabled" {
						if err := m.SetEnabled(plugin.WAF, true); err != nil {
							t.Fatal(err)
						}
					}
					if cached == "disabled" || cached == "enabled" {
						if _, err := s.Status(t.Context()); err != nil {
							t.Fatal(err)
						}
						if err := m.SetEnabled(plugin.WAF, false); err != nil {
							t.Fatal(err)
						}
					}
					if err := m.SetEnabled(plugin.WAF, true); err != nil {
						t.Fatal(err)
					}
					ctx := context.WithValue(t.Context(), loadFailureKey{}, loadFailure{stage, failure})
					if _, err := s.Status(ctx); !errors.Is(err, failure) {
						t.Errorf("interrupted admission returned %v; want %v", err, failure)
					}
					request := httptest.NewRequest("GET", "https://example.test/.env", nil)
					if result := s.Inspect(request, "203.0.113.1"); result.Action != "block" {
						t.Fatal("interrupted request disabled later protection", result)
					}
					status, err := s.Status(t.Context())
					if err != nil || !status.Enabled || status.LastError != "" || len(status.Events) != 1 {
						t.Fatalf("retry did not recover a healthy runtime: %+v, %v", status, err)
					}
				})
			}
		}
	}
}

func TestConfigurationReadFailureCanRecover(t *testing.T) {
	s, m := newService(t)
	if err := m.WithData(plugin.WAF, false, 0, func(dir string, _ uint64) error {
		return os.WriteFile(filepath.Join(dir, "settings.json"), []byte("invalid json"), 0600)
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.Status(t.Context()); err == nil || errors.Is(err, plugin.ErrInactive) {
			t.Fatal("configuration error was hidden as an inactive installation", err)
		}
	}
	if err := m.WithData(plugin.WAF, false, 0, func(dir string, _ uint64) error {
		return plugin.WritePrivate(filepath.Join(dir, "settings.json"), Defaults())
	}); err != nil {
		t.Fatal(err)
	}
	if result := s.Inspect(httptest.NewRequest("GET", "https://example.test/.env", nil), "203.0.113.1"); result.Action != "block" {
		t.Fatal("repaired configuration did not recover protection", result)
	}
}
