package theme

import (
	"path/filepath"
	"testing"
)

// Match the former baseView reads, including its repeated Active projections.
// Neither branch includes content storage, template execution or HTTP output.
func BenchmarkThemePageProjection(b *testing.B) {
	m := NewManager(filepath.Join("..", "..", "themes"), "chunnel", WithSettingsDir(b.TempDir()))
	if err := m.LoadExplicit("chunnel"); err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"separate", "combined"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if mode == "separate" {
					_ = m.SettingsSnapshot()
					_ = m.Active().View
					_ = m.Active().Slug
					_ = m.Active().Version
					_ = m.SettingsBodyClasses()
					_ = m.SettingsCSSSnapshot()
				} else {
					if _, err := m.PageSnapshotContext(b.Context()); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
