package waf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

type geoTransport func(*http.Request) (*http.Response, error)

func (f geoTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func geoResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func geoFixtureAnswer(r *http.Request) (*http.Response, error) {
	ip := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	switch r.URL.Hostname() {
	case "free.freeipapi.com":
		return geoResponse(200, fmt.Sprintf(`{"ipAddress":%q,"countryCode":"US","regionName":"California","cityName":"Mountain View"}`, ip)), nil
	case "api.country.is":
		return geoResponse(200, fmt.Sprintf(`{"ip":%q,"country":"US","city":null,"subdivision":null}`, ip)), nil
	case "ipwho.is":
		return geoResponse(200, fmt.Sprintf(`{"ip":%q,"success":true,"country_code":"US","region":"California","city":"Mountain View"}`, ip)), nil
	default:
		return nil, errors.New("unexpected endpoint")
	}
}

func testGeoResolver(t *testing.T, transport geoTransport) *geoResolver {
	t.Helper()
	g := newGeoResolver(&http.Client{Transport: transport, Timeout: time.Second})
	for i := range g.providers {
		g.providers[i].interval = 0
	}
	g.configure(Defaults(), 1, t.Context(), nil, true)
	t.Cleanup(g.close)
	return g
}

func waitGeo(t *testing.T, g *geoResolver, ip string) GeoResult {
	t.Helper()
	r, done := g.lookup(ip, 1, 1, true)
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("lookup stalled")
		}
		r, _ = g.lookup(ip, 1, 1, true)
	}
	return r
}

func TestGeoConsensusExplainsAgreementAndConflict(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		countries                   []string
		country, status, confidence string
		score                       int
	}{
		{"three agree", []string{"US", "US", "US"}, "US", "resolved", "high", 95},
		{"two agree and failure", []string{"US", "US", ""}, "US", "resolved", "medium", 80},
		{"single source", []string{"US", "", ""}, "US", "resolved", "low", 45},
		{"majority conflict", []string{"US", "US", "DE"}, "US", "conflict", "conflict", 53},
		{"tie", []string{"US", "DE", ""}, "", "conflict", "conflict", 0},
		{"three disagree", []string{"US", "JP", "DE"}, "", "conflict", "conflict", 0},
		{"no results", []string{"", "", ""}, "", "unavailable", "unknown", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sources []GeoSource
			for i, c := range tc.countries {
				status := "ok"
				if c == "" {
					status = "error"
				}
				sources = append(sources, GeoSource{Provider: geoProviders[i].id, Status: status, CountryCode: c})
			}
			r := geoConsensus("8.8.8.8", sources, time.Now())
			if r.CountryCode != tc.country || r.Status != tc.status || r.Confidence != tc.confidence || r.Score != tc.score {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestGeoAdaptersValidateAddressSchemaAndBoundResponses(t *testing.T) {
	for _, p := range geoProviders {
		t.Run(p.id, func(t *testing.T) {
			s, _ := p.query(t.Context(), &http.Client{Transport: geoTransport(geoFixtureAnswer)}, netip.MustParseAddr("8.8.8.8"))
			if s.Status != "ok" || s.CountryCode != "US" {
				t.Fatal(s)
			}
		})
	}
	for _, body := range []string{`{"ip":"1.1.1.1","country":"US"}`, `{"ip":"8.8.8.8","country":"ZZ"}`, `{"country":"US"}`, `invalid`, strings.Repeat("x", 33<<10)} {
		s, _ := geoProviders[1].query(t.Context(), &http.Client{Transport: geoTransport(func(*http.Request) (*http.Response, error) { return geoResponse(200, body), nil })}, netip.MustParseAddr("8.8.8.8"))
		if s.Status == "ok" || s.CountryCode != "" {
			t.Fatal("invalid upstream data accepted", s)
		}
	}
}

func TestGeoDeduplicatesConcurrentQueriesAndCaches(t *testing.T) {
	var calls atomic.Int32
	gate := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(gate) }) })
	g := testGeoResolver(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		select {
		case <-gate:
			return geoFixtureAnswer(r)
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	var wg sync.WaitGroup
	for range 40 {
		wg.Add(1)
		go func() { defer wg.Done(); g.lookup("::ffff:8.8.8.8", 1, 1, false) }()
	}
	wg.Wait()
	once.Do(func() { close(gate) })
	r := waitGeo(t, g, "8.8.8.8")
	if r.Score != 95 || r.City != "Mountain View" || r.Region != "California" || calls.Load() != 3 {
		t.Fatal(r, calls.Load())
	}
	r.Sources[0].CountryCode = "DE"
	for range 20 {
		cached := waitGeo(t, g, "8.8.8.8")
		if !cached.Cached || cached.Sources[0].CountryCode != "US" {
			t.Fatal("cache mutated", cached)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("cache hit contacted provider")
	}
}

func TestGeoSkipsPrivateReservedAndManualMappings(t *testing.T) {
	var calls atomic.Int32
	g := testGeoResolver(t, func(r *http.Request) (*http.Response, error) { calls.Add(1); return geoFixtureAnswer(r) })
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "203.0.113.1", "2001:db8::1", "::1", "100.64.0.1", "169.254.169.254", "fe80::1%eth0"} {
		if r := waitGeo(t, g, ip); r.Status != "private" {
			t.Fatal(r)
		}
	}
	s := Defaults()
	s.GeoNetworks = []GeoNetwork{{"8.8.0.0/16", "US"}, {"8.8.8.0/24", "JP"}}
	g.configure(s, 1, t.Context(), nil, false)
	if r := waitGeo(t, g, "8.8.8.8"); r.Status != "manual" || r.CountryCode != "JP" || r.Score != 0 {
		t.Fatal(r)
	}
	if calls.Load() != 0 {
		t.Fatal("nonpublic/mapped address disclosed")
	}
	s.GeoNetworks = nil
	g.configure(s, 1, t.Context(), nil, false)
	if r := waitGeo(t, g, "8.8.8.8"); r.Score != 95 {
		t.Fatal("removing manual override did not use auto", r)
	}
}

func TestGeoRateLimitQuotaCooldownAndFailureCaching(t *testing.T) {
	var calls atomic.Int32
	g := testGeoResolver(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		response := geoResponse(429, `{}`)
		response.Header.Set("Retry-After", "3600")
		return response, nil
	})
	r := waitGeo(t, g, "8.8.8.8")
	if r.Status != "unavailable" || calls.Load() != 3 {
		t.Fatal(r, calls.Load())
	}
	for _, ip := range []string{"8.8.8.8", "9.9.9.9"} {
		if r = waitGeo(t, g, ip); r.Status != "unavailable" {
			t.Fatal(r)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("queried during cooldown")
	}
	for _, s := range g.statuses() {
		if s.CooldownUntil.Before(time.Now().Add(59 * time.Minute)) {
			t.Fatal(s)
		}
	}
	g.mu.Lock()
	g.usage["ipwhois"] = geoUsage{Day: time.Now().UTC().Format("2006-01-02"), Count: 900}
	g.mu.Unlock()
	r = waitGeo(t, g, "8.8.4.4")
	if r.Sources[2].Message != "今日查询额度已用完" || calls.Load() != 3 {
		t.Fatal(r, calls.Load())
	}
}

func TestGeoCancellationSwitchAndBoundedQueue(t *testing.T) {
	started := make(chan struct{}, 8)
	g := testGeoResolver(t, func(r *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	_, done := g.lookup("8.8.8.8", 1, 1, false)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	busy := 0
	for i := 0; i < 400; i++ {
		r, _ := g.lookup(fmt.Sprintf("11.0.%d.%d", i/250, i%250+1), 1, 1, false)
		if r.Status == "busy" {
			busy++
		}
	}
	if busy == 0 || len(g.pending) > 258 {
		t.Fatal("unbounded queue", busy, len(g.pending))
	}
	s := Defaults()
	s.GeoLookup.Enabled = false
	g.configure(s, 1, t.Context(), nil, false)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disable did not cancel active requests")
	}
	if r := waitGeo(t, g, "8.8.8.8"); r.Status != "disabled" {
		t.Fatal(r)
	}
	if len(g.cache) != 0 {
		t.Fatal("cancelled lookup updated cache")
	}
}

func TestGeoServiceAutomaticNonblockingPersistenceAndSelection(t *testing.T) {
	s, m := newService(t)
	s.geo.close()
	var calls atomic.Int32
	s.geo = newGeoResolver(&http.Client{Transport: geoTransport(func(r *http.Request) (*http.Response, error) { calls.Add(1); return geoFixtureAnswer(r) })})
	for i := range s.geo.providers {
		s.geo.providers[i].interval = 0
	}
	if err := m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	s.Inspect(httptest.NewRequest("GET", "https://example.test/.env", nil), "8.8.8.8")
	r, err := s.LookupGeography(t.Context(), "8.8.8.8")
	if err != nil || r.Score != 95 {
		t.Fatal(r, err)
	}
	status, err := s.Status(t.Context())
	if err != nil || status.Events[0].CountryCode != "US" || status.Geography["8.8.8.8"].Score != 95 {
		t.Fatal(status, err)
	}
	s.flush()
	s.Close()
	restored := New(m)
	t.Cleanup(restored.Close)
	restored.geo.client = &http.Client{Transport: geoTransport(func(*http.Request) (*http.Response, error) {
		t.Error("persisted cache missed")
		return nil, errors.New("network forbidden")
	})}
	r, err = restored.LookupGeography(t.Context(), "8.8.8.8")
	if err != nil || r.Score != 95 || !r.Cached {
		t.Fatal(r, err)
	}
	stats := restored.geo.statuses()
	if stats[0].UsedToday != 1 {
		t.Fatal("quota usage not persisted", stats)
	}
	if _, err := restored.LookupGeography(t.Context(), "https://localhost"); err == nil {
		t.Fatal("URL accepted as IP")
	}
	config := status.Settings
	config.GeoLookup.Enabled = false
	if _, err := restored.Save(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	r, err = restored.LookupGeography(t.Context(), "8.8.8.8")
	if err != nil || r.Status != "disabled" {
		t.Fatal(r, err)
	}
}

func TestGeoInspectionAndStatusDoNotWaitForNetwork(t *testing.T) {
	s, m := newService(t)
	s.geo.close()
	started := make(chan struct{}, 3)
	s.geo = newGeoResolver(&http.Client{Transport: geoTransport(func(r *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})})
	if err := m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	returned := make(chan error, 1)
	go func() {
		s.Inspect(httptest.NewRequest("GET", "https://example.test/.env", nil), "8.8.8.8")
		_, err := s.Status(context.Background())
		returned <- err
	}()
	select {
	case err := <-returned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("traffic/status blocked on geolocation")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("no automatic lookup queued")
	}
}

func TestGeoProviderSelectionInvalidatesCachedConsensus(t *testing.T) {
	var calls atomic.Int32
	g := testGeoResolver(t, func(r *http.Request) (*http.Response, error) { calls.Add(1); return geoFixtureAnswer(r) })
	if r := waitGeo(t, g, "8.8.8.8"); r.Score != 95 {
		t.Fatal(r)
	}
	s := Defaults()
	s.GeoLookup.Providers = []string{"countryis"}
	g.configure(s, 1, t.Context(), nil, false)
	if r := waitGeo(t, g, "8.8.8.8"); r.Score != 45 || len(r.Sources) != 1 || r.Sources[0].Provider != "countryis" {
		t.Fatal(r)
	}
	if calls.Load() != 4 {
		t.Fatal("unselected providers queried", calls.Load())
	}
}

func TestGeoOldSettingsGetDefaultsAndValidateProviders(t *testing.T) {
	dir := t.TempDir()
	raw, _ := json.Marshal(Defaults())
	var object map[string]json.RawMessage
	json.Unmarshal(raw, &object)
	delete(object, "geo_lookup")
	old, _ := json.Marshal(object)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), old, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := readSettings(dir)
	if err != nil || !s.GeoLookup.Enabled || len(s.GeoLookup.Providers) != 3 {
		t.Fatal(s, err)
	}
	for _, providers := range [][]string{nil, {"countryis", "countryis"}, {"https://localhost"}, {"missing"}} {
		s := Defaults()
		s.GeoLookup.Providers = providers
		if Validate(s) == nil {
			t.Fatal("invalid provider config accepted", providers)
		}
	}
	for _, invalid := range []string{`{}`, `{"unknown":true}`, strings.Replace(string(old), `"mode":"block"`, `"mode":"block","unknown":true`, 1)} {
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readSettings(dir); err == nil {
			t.Fatal("migration bypassed policy validation", invalid)
		}
	}
}

func TestGeoLifecycleReloadRetainsUnflushedQuota(t *testing.T) {
	g := testGeoResolver(t, geoFixtureAnswer)
	if r := waitGeo(t, g, "8.8.8.8"); r.Score != 95 {
		t.Fatal(r)
	}
	g.mu.Lock()
	u := g.usage["ipwhois"]
	u.Cooldown = time.Now().Add(time.Hour)
	g.usage["ipwhois"] = u
	g.mu.Unlock()
	stale := &geoDisk{Usage: map[string]geoUsage{"ipwhois": {Day: time.Now().UTC().Format("2006-01-02"), Count: 0}}}
	g.configure(Defaults(), 2, nil, stale, true)
	g.configure(Defaults(), 3, t.Context(), nil, true)
	for _, s := range g.statuses() {
		if s.UsedToday != 1 {
			t.Fatal("lifecycle reset quota", s)
		}
		if s.ID == "ipwhois" && s.CooldownUntil.Before(time.Now()) {
			t.Fatal("lifecycle reset cooldown", s)
		}
	}
}

// Optional smoke test, explicitly enabled for a few public resolver IPs only.
func TestGeoLiveProviders(t *testing.T) {
	if os.Getenv("NEWPRESS_WAF_GEO_LIVE") != "1" {
		t.Skip("requires explicit live API check")
	}
	g := newGeoResolver(nil)
	defer g.close()
	g.configure(Defaults(), 1, t.Context(), nil, true)
	r, done := g.lookup("8.8.8.8", 1, 1, true)
	if done != nil {
		select {
		case <-done:
			r, _ = g.lookup("8.8.8.8", 1, 1, true)
		case <-time.After(10 * time.Second):
			t.Fatal("live query timed out")
		}
	}
	data, _ := json.Marshal(r)
	t.Log(string(data))
	if r.Responded == 0 {
		t.Fatal("all providers unavailable")
	}
}
