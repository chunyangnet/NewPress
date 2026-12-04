package waf

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"newpress.local/newpress/internal/plugin"
)

// Exact beta.5 disk schemas: its decoder rejects unknown JSON fields.
type beta5Settings struct {
	Version       uint64          `json:"version"`
	Mode          string          `json:"mode"`
	Rules         map[string]bool `json:"rules"`
	RatePerMinute int             `json:"rate_per_minute"`
	BodyLimitKiB  int             `json:"body_limit_kib"`
	RetentionDays int             `json:"retention_days"`
	Access        []AccessEntry   `json:"access"`
	Custom        []CustomRule    `json:"custom"`
	GeoNetworks   []GeoNetwork    `json:"geo_networks"`
}

type beta5History struct {
	Since   time.Time `json:"since"`
	NextID  uint64    `json:"next_id"`
	Events  []Event   `json:"events"`
	Buckets []Bucket  `json:"buckets"`
}

func TestPersistenceReadableByBeta5AndReload(t *testing.T) {
	s, manager := newService(t)
	if err := manager.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	config := Defaults()
	config.GeoLookup = GeoSettings{false, []string{"countryis"}}
	config.RatePerMinute = 31
	saved, err := s.Save(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	s.Inspect(httptest.NewRequest("GET", "https://example.test/.env", nil), "203.0.113.9")
	s.flush()
	err = manager.WithDataContext(t.Context(), plugin.WAF, false, 0, func(dir string, _ uint64) error {
		legacy, err := plugin.ReadPrivate[beta5Settings](filepath.Join(dir, "settings.json"), 256<<10)
		if err != nil || legacy.RatePerMinute != 31 || legacy.Version != saved.Version {
			t.Fatalf("beta.5 policy: %+v, %v", legacy, err)
		}
		history, err := plugin.ReadPrivate[beta5History](filepath.Join(dir, "events.json"), 8<<20)
		if err != nil || len(history.Events) != 1 {
			t.Fatalf("beta.5 events: %+v, %v", history, err)
		}
		loaded, err := readSettings(dir)
		if err != nil || !reflect.DeepEqual(loaded, saved) {
			t.Fatalf("new settings reload: %+v, %v", loaded, err)
		}
		// A beta.5 save after rollback must remain readable on re-upgrade.
		legacy.Version++
		legacy.RatePerMinute = 42
		if err := plugin.WritePrivate(filepath.Join(dir, "settings.json"), legacy); err != nil {
			return err
		}
		loaded, err = readSettings(dir)
		if err != nil || loaded.RatePerMinute != 42 {
			t.Fatalf("rollback policy edit: %+v, %v", loaded, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSettingsInterruptedCommitRetainsPreviousPair(t *testing.T) {
	dir := t.TempDir()
	previous := Defaults()
	previous.GeoLookup = GeoSettings{false, []string{"countryis"}}
	if err := writeSettings(dir, Defaults(), previous); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(dir, "settings.json")
	encoded, err := os.ReadFile(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(policy); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(policy, 0700); err != nil {
		t.Fatal(err)
	}
	next := Defaults()
	next.Version++
	next.RatePerMinute = 50
	if err := writeSettings(dir, previous, next); err == nil {
		t.Fatal("blocked policy replacement succeeded")
	}
	if err := os.Remove(policy); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readSettings(dir)
	if err != nil || !reflect.DeepEqual(loaded, previous) {
		t.Fatalf("staged settings replaced committed pair: %+v, %v", loaded, err)
	}
}

func TestInlineGeographyMigrationPreservesHistory(t *testing.T) {
	s, manager := newService(t)
	if err := manager.SetEnabled(plugin.WAF, true); err != nil {
		t.Fatal(err)
	}
	err := manager.WithDataContext(t.Context(), plugin.WAF, false, 0, func(dir string, _ uint64) error {
		old := Defaults()
		old.GeoLookup.Enabled = false
		if err := plugin.WritePrivate(filepath.Join(dir, "settings.json"), old); err != nil {
			return err
		}
		return plugin.WritePrivate(filepath.Join(dir, "events.json"), history{Since: time.Now(), NextID: 7, Events: []Event{{ID: 7, Time: time.Now(), IP: "203.0.113.9"}}, Geography: &geoDisk{Usage: map[string]geoUsage{"ipwhois": {Day: time.Now().UTC().Format("2006-01-02"), Count: 12}}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	status, err := s.Status(t.Context())
	if err != nil || len(status.Events) != 1 || status.Settings.GeoLookup.Enabled {
		t.Fatalf("inline migration: %+v, %v", status, err)
	}
	s.Inspect(httptest.NewRequest("GET", "https://example.test/.env", nil), "203.0.113.9")
	s.flush()
	err = manager.WithDataContext(t.Context(), plugin.WAF, false, 0, func(dir string, _ uint64) error {
		if _, err := plugin.ReadPrivate[beta5History](filepath.Join(dir, "events.json"), 8<<20); err != nil {
			return err
		}
		geo, err := plugin.ReadPrivate[geoDisk](filepath.Join(dir, "geography.json"), 8<<20)
		if err != nil || geo.Usage["ipwhois"].Count != 12 {
			t.Fatalf("migrated quota: %+v, %v", geo, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestGeoSettingsSidecarFailureDoesNotChangePolicy(t *testing.T) {
	dir := t.TempDir()
	previous := Defaults()
	if err := plugin.WritePrivate(filepath.Join(dir, "settings.json"), policyDisk{Settings: previous}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "geo-settings.json"), 0700); err != nil {
		t.Fatal(err)
	}
	next := Defaults()
	next.Version++
	if err := writeSettings(dir, previous, next); err == nil {
		t.Fatal("blocked sidecar replacement succeeded")
	}
	legacy, err := plugin.ReadPrivate[beta5Settings](filepath.Join(dir, "settings.json"), 256<<10)
	if err != nil || legacy.Version != previous.Version {
		t.Fatal(legacy, err)
	}
}
