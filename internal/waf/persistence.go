package waf

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"

	"newpress.local/newpress/internal/plugin"
)

// Keep the strict beta.5 policy schema readable after a core rollback.
// The API still exposes the complete Settings value.
type policyDisk struct {
	Settings
	GeoLookup *GeoSettings `json:"geo_lookup,omitempty"`
}

type geoSettingsEntry struct {
	Policy   string      `json:"policy"`
	Settings GeoSettings `json:"settings"`
}

type geoSettingsDisk struct {
	Current  geoSettingsEntry `json:"current"`
	Previous geoSettingsEntry `json:"previous"`
}

func policyKey(settings Settings) string {
	encoded, _ := json.Marshal(policyDisk{Settings: settings})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func writeSettings(dir string, previous, next Settings) error {
	// Stage both generations first. Replacing settings.json is the commit
	// point: a failed or interrupted policy write still reads the old pair.
	geography := geoSettingsDisk{
		Current:  geoSettingsEntry{policyKey(next), next.GeoLookup},
		Previous: geoSettingsEntry{policyKey(previous), previous.GeoLookup},
	}
	if err := plugin.WritePrivate(filepath.Join(dir, "geo-settings.json"), geography); err != nil {
		return err
	}
	return plugin.WritePrivate(filepath.Join(dir, "settings.json"), policyDisk{Settings: next})
}
