package theme

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"testing"
	"time"
)

func TestThemePageReadsCancelWhileLocked(t *testing.T) {
	for _, operation := range []string{"page", "preview", "manifest", "templates", "list", "render"} {
		t.Run(operation, func(t *testing.T) {
			m, _, _ := persistentThemeFixture(t)
			m.mu.Lock()
			defer m.mu.Unlock()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "page":
					_, err = m.PageSnapshotContext(ctx)
				case "preview":
					_, _, _, _, err = m.PreviewSettingsContext(ctx, nil)
				case "manifest":
					_, err = m.ActiveContext(ctx)
				case "templates":
					_, err = m.HasTemplateContext(ctx, "home")
				case "list":
					_, err = m.ListContext(ctx)
				case "render":
					err = m.RenderPublicContext(ctx, io.Discard, "home", nil, nil)
				}
				done <- err
			}()
			select {
			case <-done:
				t.Fatal("read passed writer lock")
			case <-time.After(25 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled theme page read waited for lock holder")
			}
		})
	}
}

func TestThemePageSnapshotKeepsDerivedStylesAndIdentity(t *testing.T) {
	schema := &settingSchema{Properties: map[string]settingProperty{
		"accent": {Type: "string", UI: fieldUI{Control: "color", CSSVariable: "--accent"}},
		"style":  {Type: "string", UI: fieldUI{ClassPrefix: "style-"}},
	}}
	m := &Manager{info: Manifest{Slug: "first", Version: "1.0.0", Templates: map[string]string{"home": "home.html"}}, settingsSchema: schema, settings: map[string]any{"accent": "#123456", "style": "light"}}
	page, err := m.PageSnapshotContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if page.CSS != m.SettingsCSSSnapshot() || page.Classes != m.SettingsBodyClasses() || page.Settings.Revision != m.SettingsSnapshot().Revision {
		t.Fatal("page projection differs from published settings")
	}
	m.mu.Lock()
	m.info.Slug, m.info.Version = "second", "2.0.0"
	m.settings["accent"], m.settings["style"] = "#abcdef", "dark"
	m.mu.Unlock()
	if page.Manifest.Slug != "first" || page.Settings.Theme != "first" || page.Manifest.Version != "1.0.0" || page.Settings.Values["accent"] != "#123456" || page.Classes != "style-light" || !bytes.Contains([]byte(page.CSS.CSS), []byte("#123456")) {
		t.Fatal("published update changed captured page")
	}
	page.Manifest.Templates["home"] = "external.html"
	page.Settings.Values["accent"] = "#eeeeee"
	if m.Active().Templates["home"] != "home.html" || m.SettingsSnapshot().Values["accent"] != "#abcdef" {
		t.Fatal("page aliases manager state")
	}
}

type cancelThemeWriter struct {
	bytes.Buffer
	cancel context.CancelFunc
	writes int
}

func (w *cancelThemeWriter) Write(p []byte) (int, error) {
	w.writes++
	n, err := w.Buffer.Write(p)
	w.cancel()
	return n, err
}

func TestThemeRenderingStopsAfterCancellation(t *testing.T) {
	parsed := template.Must(template.New("base").Parse(`prefix {{.}} suffix`))
	m := &Manager{templates: map[string]*template.Template{"home": parsed}, info: Manifest{Slug: "sample"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &cancelThemeWriter{cancel: cancel}
	err := m.RenderPublicContext(ctx, w, "home", "private", nil)
	if !errors.Is(err, context.Canceled) || w.writes != 1 || w.String() != "prefix " {
		t.Fatal("render continued after cancellation", w.writes, err)
	}
}
