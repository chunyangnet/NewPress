package commentorigin

import (
	"net/netip"
	"strings"
	"testing"

	"newpress.local/newpress/internal/plugin"
)

func TestTrustedProxyHostsValidationAndPersistence(t *testing.T) {
	for _, invalid := range []string{"0.0.0.0/0", "172.16.0.0/12", "172.30.30.0/24", "::/0", "fd00::/64", "0.0.0.0", "224.0.0.1", "169.254.169.254", "192.0.2.1", "example.test", "172.30.30.128:80", "fe80::1%eth0", strings.Repeat("10.0.0.1\n", 65), strings.Repeat(" ", 4097)} {
		if _, err := ParseTrustedProxies(invalid); err == nil {
			t.Errorf("accepted invalid proxy setting %q", invalid)
		}
	}
	const value = "172.30.30.128\n172.30.30.128/32, ::ffff:172.30.30.128\nfd00::2/128\n127.0.0.1\n8.8.8.8"
	prefixes, err := ParseTrustedProxies(value)
	if err != nil || len(prefixes) != 4 || prefixes[0] != netip.MustParsePrefix("172.30.30.128/32") || prefixes[1] != netip.MustParsePrefix("fd00::2/128") {
		t.Fatalf("proxy addresses = %v, %v", prefixes, err)
	}
	s, _, root := originFixture(t)
	settings := Defaults()
	settings.TrustedProxies = value
	saved, err := s.Save(settings, false)
	if err != nil || saved.TrustedProxies != value {
		t.Fatalf("proxy save = %+v, %v", saved, err)
	}
	restarted := New(plugin.NewManager(root))
	loaded, err := restarted.Settings()
	if err != nil || loaded.TrustedProxies != value || loaded.Version != saved.Version {
		t.Fatalf("proxy persistence = %+v, %v", loaded, err)
	}
	loaded.TrustedProxies = "172.30.30.0/24"
	if _, err := restarted.Save(loaded, false); err == nil {
		t.Fatal("broad proxy trust was saved")
	}
	loaded, err = restarted.Settings()
	if err != nil || loaded.TrustedProxies != value || loaded.Version != saved.Version {
		t.Fatal("invalid save changed live proxy trust")
	}
	loaded.TrustedProxies = ""
	if _, err := restarted.Save(loaded, false); err != nil {
		t.Fatal(err)
	}
	loaded, err = New(plugin.NewManager(root)).Settings()
	if err != nil || loaded.TrustedProxies != "" {
		t.Fatal("proxy reset did not survive restart")
	}
}
