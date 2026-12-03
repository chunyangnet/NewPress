package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/theme"
)

func TestAppearancePreviewFinalHTMLLimit(t *testing.T) {
	for _, page := range []string{"home", "article"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			for _, boundary := range []string{"under", "exact", "over"} {
				t.Run(page+"/"+method+"/"+boundary, func(t *testing.T) {
					s, h, _, _, _, cookie, owner := newProfileCommitServer(t)
					// Valid installed template text, not an impossible persisted post
					// title: template loading permits this and the real route renders it.
					base := `<html><head></head><body><select><option>choice</option></select></body></html>`
					inserted := len(withFeedbackAssets(withSelectAssets([]byte(base), "home"))) - len(base)
					if inserted <= 1 {
						t.Fatal("fixture did not insert assets")
					}
					wantSize := theme.MaxRenderBytes
					if boundary == "under" {
						wantSize--
					}
					if boundary == "over" {
						wantSize++
					}
					markup := strings.Replace(base, "</body>", strings.Repeat("x", wantSize-inserted-len(base))+"</body>", 1)
					m, _ := appearancePreviewThemes(t, markup)
					s.themes = m
					var raw theme.RenderBuffer
					if err := m.Render(&raw, "home", nil); err != nil || raw.Len() >= theme.MaxRenderBytes {
						t.Fatal("template must fit before insertion", raw.Len(), err)
					}
					if _, err := s.repository.Create(t.Context(), content.PostInput{Title: "Small valid article", Slug: "size-limit", Status: content.StatusPublish}); err != nil {
						t.Fatal(err)
					}
					target := "https://example.test/admin/appearance/preview/?page=" + page
					form := url.Values{"csrf_token": {owner.CSRFToken}, "accent": {"#19ab57"}}
					var w *httptest.ResponseRecorder
					if method == http.MethodPost {
						w = serveContentForm(h, cookie, target, "https://example.test", form)
					} else {
						w = serveCookieRequest(h, method, target, cookie, nil)
					}
					var doc map[string]string
					if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
						t.Fatal(err)
					}
					if boundary == "over" {
						if w.Code != 500 || doc["error"] != "preview_render_failed" || doc["html"] != "" || doc["css"] != "" || w.Body.Len() > 1000 || w.Header().Get("Cache-Control") != "no-store" {
							t.Fatalf("oversized preview committed: status=%d bytes=%d", w.Code, w.Body.Len())
						}
					} else if w.Code != 200 || len(doc["html"]) != wantSize || !strings.Contains(doc["html"], "chunnel-selects") {
						t.Fatalf("bounded preview failed: status=%d bytes=%d want=%d", w.Code, len(doc["html"]), wantSize)
					}
				})
			}
		}
	}
}
