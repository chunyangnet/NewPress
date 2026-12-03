package mediausage

import (
	"errors"
	"slices"
	"testing"

	"newpress.local/newpress/internal/content"
)

func TestSiteFooterProtectsLibraryReferences(t *testing.T) {
	s, item := newUsageTestService(t, content.NewMemoryRepository(false))
	current := s.settings.Snapshot()
	cfg := current.Settings
	cfg.Integrations.FooterHTML = `<p><a href="` + item.PublicURL + `">Download</a></p>`
	published, fields, err := s.settings.Save(current.Revision, cfg)
	if err != nil || len(fields) != 0 {
		t.Fatalf("save footer: %v, %v", fields, err)
	}
	report, err := s.Report(t.Context(), item, Access{Settings: true}, 0)
	if err != nil || len(report.Items) != 1 || report.Items[0].Source != SourceSite || !slices.Equal(report.Items[0].Fields, []string{"footer_html"}) || report.Items[0].Title == "" {
		t.Errorf("footer usage: %#v, %v", report, err)
	}
	hidden, err := s.Report(t.Context(), item, Access{}, 0)
	if err != nil || hidden.Hidden != 1 || len(hidden.Items) != 0 {
		t.Errorf("hidden footer usage: %#v, %v", hidden, err)
	}
	if err := s.Trash(t.Context(), item.ID, item.Version); !errors.Is(err, ErrInUse) {
		t.Fatalf("trash while in footer: %v", err)
	}
	clean, err := s.settings.Reset(published.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Trash(t.Context(), item.ID, item.Version); err != nil {
		t.Fatal(err)
	}
	if _, fields, err = s.settings.Save(clean.Revision, cfg); err != nil || fields["footer_html"] == "" {
		t.Fatalf("retired media in footer: %v, %v", fields, err)
	}
	if got := s.settings.Snapshot(); got.Revision != clean.Revision || got.Settings.IntegrationValues().FooterHTML != "" {
		t.Fatal("a rejected footer was published")
	}
	cfg.Integrations.FooterHTML = item.PublicURL
	if _, fields, err = s.settings.Save(clean.Revision, cfg); err != nil || len(fields) != 0 {
		t.Fatalf("plain footer text was treated as a media reference: %v, %v", fields, err)
	}
}
