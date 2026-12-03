package httpserver

import (
	"context"
	"reflect"
	"testing"
)

func TestBaseViewThemeSnapshotSurvivesNavigationUpdate(t *testing.T) {
	s, _, _, _, _, _, _ := newProfileCommitServer(t)
	before, err := s.themes.PageSnapshotContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	store := &navigationReadStore{Store: s.navigation}
	reached := false
	store.after = func(context.Context) {
		store.after = nil
		reached = true
		if err := s.themes.LoadExplicit("starter"); err != nil {
			t.Fatal(err)
		}
	}
	s.navigation = store
	view := s.baseViewContext(t.Context(), "Preview", "", "/")
	if !reached || s.themes.Active().Slug == before.Manifest.Slug {
		t.Fatal("theme update boundary not reached")
	}
	if view.Site.ActiveTheme != before.Manifest.Slug || view.Site.ThemeVersion != before.Manifest.Version || view.ThemeClass != before.Classes || view.ThemeCSSURL != "/theme-settings.css?v="+before.CSS.Revision || !reflect.DeepEqual(view.ThemeValues, before.Settings.Values) {
		t.Fatal("one page mixed settings and theme identities")
	}
}
