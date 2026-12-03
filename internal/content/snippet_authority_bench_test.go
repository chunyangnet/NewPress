package content

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"newpress.local/newpress/internal/contenthtml"
)

func BenchmarkSnippetReadAuthority(b *testing.B) {
	for _, kind := range []string{"memory", "file"} {
		for _, scenario := range []string{"history", "large-post", "100-posts"} {
			b.Run(kind+"/"+scenario, func(b *testing.B) {
				var r Repository = NewMemoryRepository(false)
				if kind == "file" {
					var err error
					r, err = NewFileRepository(filepath.Join(b.TempDir(), "content.json"), false)
					if err != nil {
						b.Fatal(err)
					}
				}
				a := SnippetAccess{UserID: 17, Identity: "user:17", Actor: "editor", Read: true, Manage: true}
				var s Snippet
				revisions := 2
				if scenario == "history" {
					revisions = 100
				}
				for i := 0; i < revisions; i++ {
					var err error
					s, err = r.SaveSnippet(b.Context(), s.ID, Mutation{ExpectedVersion: s.Version}, SnippetInput{"shared", "<p>" + strings.Repeat("b", 8<<10) + "</p>", SnippetShared}, a)
					if err != nil {
						b.Fatal(err)
					}
				}
				g := SnippetReadGuard{Snippets: []Snippet{s}, Manage: true}
				u := SnippetUpdate{SnippetID: s.ID, SnippetVersion: s.Version}
				if scenario != "history" {
					g.Write = true
					count := 1
					if scenario == "100-posts" {
						count = 100
					}
					body := "<p>source</p>"
					if scenario == "large-post" {
						body = "<p>" + strings.Repeat("p", 1500<<10) + "</p>"
					}
					body += contenthtml.SnippetShell(contenthtml.SnippetKey{ID: s.ID, Version: 1})
					for i := 0; i < count; i++ {
						p, err := r.Create(b.Context(), PostInput{Title: fmt.Sprintf("post %d", i), AuthorID: a.UserID, ContentSource: body})
						if err != nil {
							b.Fatal(err)
						}
						u.Items = append(u.Items, SnippetSelection{ID: p.ID, Version: p.Version})
					}
					g.Posts = u.Items
				}
				ctx := WithSnippetAccess(b.Context(), func(context.Context) (SnippetAccess, error) { return a, nil })
				b.Run("rebuild", func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						var err error
						if scenario == "history" {
							_, err = r.GetSnippet(ctx, s.ID, a)
						} else {
							_, err = r.PreviewSnippetUpdate(ctx, u, a)
						}
						if err != nil {
							b.Fatal(err)
						}
					}
				})
				b.Run("metadata", func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						if err := r.CheckSnippetRead(ctx, g, a); err != nil {
							b.Fatal(err)
						}
					}
				})
			})
		}
	}
}

// This measures a direct read path common to both baseline and fixed stores.
// It does not include session I/O, private response encoding or network costs.
func BenchmarkSnippetReadSmall(b *testing.B) {
	r := NewMemoryRepository(false)
	a := snippetManager()
	s, err := r.SaveSnippet(b.Context(), 0, Mutation{}, SnippetInput{"shared", "<p>small</p>", SnippetShared}, a)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := r.GetSnippetPage(b.Context(), s.ID, a, 0, 24); err != nil {
			b.Fatal(err)
		}
	}
}
