package content

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"newpress.local/newpress/internal/contenthtml"
)

func BenchmarkSnippetDraftPreviewValidation(b *testing.B) {
	for _, kind := range []string{"memory", "file"} {
		for _, scenario := range []string{"small", "large-source", "100-references", "old-revision"} {
			b.Run(kind+"/"+scenario, func(b *testing.B) {
				var r Repository = NewMemoryRepository(false)
				if kind == "file" {
					var err error
					r, err = NewFileRepository(filepath.Join(b.TempDir(), "content.json"), false)
					if err != nil {
						b.Fatal(err)
					}
				}
				a := SnippetAccess{UserID: 7, Identity: "user:7", Actor: "editor", Read: true, Manage: true}
				source := "<p>source</p>"
				if scenario == "large-source" {
					source = "<p>" + strings.Repeat("a", 1500<<10) + "</p>"
				}
				count := 1
				if scenario == "100-references" {
					count = 100
				}
				for i := 0; i < count; i++ {
					s, err := r.SaveSnippet(b.Context(), 0, Mutation{}, SnippetInput{Title: fmt.Sprintf("shared %d", i), ContentSource: "<p>body</p>", Visibility: SnippetShared}, a)
					if err != nil {
						b.Fatal(err)
					}
					source += contenthtml.SnippetShell(contenthtml.SnippetKey{ID: s.ID, Version: 1})
					if scenario == "old-revision" {
						for range 150 {
							s, err = r.SaveSnippet(b.Context(), s.ID, Mutation{ExpectedVersion: s.Version}, SnippetInput{Title: "new revision", ContentSource: "<p>" + strings.Repeat("x", 8<<10) + "</p>", Visibility: SnippetShared}, a)
							if err != nil {
								b.Fatal(err)
							}
						}
					}
				}
				p, err := r.Create(b.Context(), PostInput{Title: "source", AuthorID: a.UserID, ContentSource: source})
				if err != nil {
					b.Fatal(err)
				}
				u := SnippetDraftRequest{PostID: p.ID, Version: p.Version}
				plan, err := r.PreviewSnippetDraft(b.Context(), u, a)
				if err != nil {
					b.Fatal(err)
				}
				b.Run("rebuild", func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						current, err := r.PreviewSnippetDraft(b.Context(), u, a)
						if err != nil || current.Digest != plan.Digest {
							b.Fatal(err)
						}
					}
				})
				b.Run("metadata", func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						if err := r.CheckSnippetDraftPreview(b.Context(), plan, a); err != nil {
							b.Fatal(err)
						}
					}
				})
			})
		}
	}
}
