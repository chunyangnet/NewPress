package waf

import (
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

func TestGeographyIsLocalAndLongestPrefixWins(t *testing.T) {
	entries := []GeoNetwork{{"8.8.0.0/16", "US"}, {"8.8.8.0/24", "JP"}, {"2606:4700::/32", "AU"}}
	if err := validateGeo(entries); err != nil {
		t.Fatal(err)
	}
	events := []Event{{IP: "8.8.8.8"}, {IP: "8.8.9.9"}, {IP: "::ffff:8.8.8.8"}, {IP: "2606:4700:4700::1111"}, {IP: "203.0.113.11"}, {IP: "127.0.0.1"}, {IP: "9.9.9.9"}}
	annotateGeography(events, entries)
	for i, want := range []string{"JP", "US", "JP", "AU", "", "", ""} {
		if events[i].CountryCode != want {
			t.Fatalf("%s: got %q, want %q", events[i].IP, events[i].CountryCode, want)
		}
	}
	annotateGeography(events, nil)
	for _, e := range events {
		if e.CountryCode != "" {
			t.Fatal("stale map location survived deletion")
		}
	}
}

func TestGeographyRejectsReservedAndInvalidMappings(t *testing.T) {
	for _, entries := range [][]GeoNetwork{{{"203.0.113.1", "CN"}}, {{"127.0.0.0/8", "US"}}, {{"192.168.1.0/24", "US"}}, {{"0.0.0.0/0", "CN"}}, {{"8.8.8.8", "ZZ"}}, {{"8.8.8.0/24", "US"}, {"8.8.8.1/24", "CN"}}, {{"2001:db8::/32", "JP"}}} {
		if err := validateGeo(entries); err == nil {
			t.Fatal("invalid mapping accepted", entries)
		}
	}
}

func TestGeographySettingsAnnotateRetainedEventsAndPersist(t *testing.T) {
	s, m := newService(t)
	if err := m.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	s.Inspect(httptest.NewRequest("GET", "https://example.test/.env", nil), "8.8.8.8")
	before, err := s.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	config := before.Settings
	config.GeoNetworks = []GeoNetwork{{"8.8.8.8", "US"}}
	saved, err := s.Save(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	config.GeoNetworks[0].Country = "CN"
	saved.GeoNetworks[0].Country = "JP"
	after, err := s.Status(t.Context())
	if err != nil || after.Events[0].CountryCode != "US" {
		t.Fatal(after, err)
	}
	if before.Events[0].CountryCode != "" || after.Buckets[0].Requests != before.Buckets[0].Requests {
		t.Fatal("map read mutated original snapshot or traffic")
	}
	s.flush()
	copy := New(m)
	defer copy.Close()
	restored, err := copy.Status(t.Context())
	if err != nil || restored.Events[0].CountryCode != "US" {
		t.Fatal(restored, err)
	}
}

func TestEventFilterExactFieldsAndTimeBounds(t *testing.T) {
	at := time.Date(2026, 12, 3, 12, 30, 0, 0, time.UTC)
	e := Event{IP: "8.8.8.8", CountryCode: "US", Time: at, Path: "/api", Method: "POST", Decision: Decision{RuleID: "sqli", Severity: "high"}}
	q := url.Values{"country": {"US"}, "method": {"POST"}, "path": {"/api"}, "rule": {"sqli"}, "severity": {"high"}, "hour": {"2026-12-03T12:00:00.000Z"}, "since": {strconv.FormatInt(at.UnixMilli(), 10)}, "until": {strconv.FormatInt(at.Add(time.Second).UnixMilli(), 10)}}
	f, err := ParseEventFilter(q)
	if err != nil || !f.Matches(e) {
		t.Fatal(f, err)
	}
	e.Path = "/api/v2"
	if f.Matches(e) {
		t.Fatal("prefix matched exact path")
	}
	e.Path = "/api"
	e.Time = at.Add(time.Second)
	if f.Matches(e) {
		t.Fatal("upper time bound was inclusive")
	}
	for _, q := range []url.Values{{"country": {"ZZ"}}, {"hour": {"bad"}}, {"since": {"NaN"}}, {"severity": {"invalid"}}, {"since": {"100"}, "until": {"99"}}} {
		if _, err := ParseEventFilter(q); err == nil {
			t.Fatal("invalid query accepted", q)
		}
	}
}
