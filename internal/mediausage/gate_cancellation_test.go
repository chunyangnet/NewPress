package mediausage

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/navigation"
)

func TestMediaUsageGateCancellation(t *testing.T) {
	for _, operation := range []string{"report", "trash", "restore", "delete", "create", "update", "series", "autosave", "navigation-items", "navigation-all", "hold-values", "hold-avatar", "snippet", "restore-revision", "import-preview", "import-apply", "submission"} {
		for _, kind := range []string{"cancel", "deadline"} {
			t.Run(operation+"/"+kind, func(t *testing.T) {
				t.Parallel()
				base := content.NewMemoryRepository(false)
				s, item := newUsageTestService(t, base)
				post, err := base.Create(t.Context(), content.PostInput{Title: "Original", Slug: "original", AuthorID: 1, Status: content.StatusDraft, ContentSource: "body"})
				if err != nil {
					t.Fatal(err)
				}
				before := s.library.Snapshot()
				ctx, cancel := context.WithCancel(t.Context())
				if kind == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 30*time.Millisecond)
				}
				defer cancel()
				s.gate.Lock()
				done := make(chan error, 1)
				go func() {
					var err error
					switch operation {
					case "hold-values":
						var release func()
						release, _, err = s.HoldValuesContext(ctx, map[string]any{"url": item.PublicURL})
						if release != nil {
							release()
						}
					case "hold-avatar":
						var release func()
						release, err = s.HoldAvatarContext(ctx, 0)
						if release != nil {
							release()
						}
					case "snippet":
						_, err = s.Content().SaveSnippet(ctx, 0, content.Mutation{}, content.SnippetInput{Title: "Snippet", ContentSource: "<p>text</p>", Visibility: content.SnippetShared}, content.SnippetAccess{Identity: "user:1", Read: true, Manage: true})
					case "restore-revision":
						_, err = s.Content().RestoreRevision(ctx, post.ID, 1, content.Mutation{ExpectedVersion: post.Version})
					case "import-preview":
						_, err = s.Content().PreviewImport(ctx, usageImportBatch())
					case "import-apply":
						_, err = s.Content().ApplyImport(ctx, usageImportBatch(), "fixture-revision")
					case "submission":
						_, err = s.Content().Submit(ctx, content.Submission{Key: strings.Repeat("a", 64), Fingerprint: strings.Repeat("b", 64), Action: "create", Input: content.PostInput{Title: "New reference", CoverURL: item.PublicURL}})
					case "report":
						_, err = s.Report(ctx, item, Access{}, 0)
					case "trash":
						err = s.Trash(ctx, item.ID, item.Version)
					case "restore":
						err = s.Restore(ctx, item.ID, item.Version)
					case "delete":
						err = s.Delete(ctx, item.ID, item.Version)
					case "create":
						_, err = s.Content().Create(ctx, content.PostInput{Title: "New", Slug: "new", Status: content.StatusDraft})
					case "update":
						_, err = s.Content().Update(ctx, post.ID, content.Mutation{ExpectedVersion: post.Version}, content.PostInput{Title: "New", Slug: post.Slug, Status: content.StatusDraft})
					case "series":
						_, err = s.Content().SaveSeries(ctx, 0, content.Mutation{}, content.SeriesInput{Kind: content.SeriesKindTopic, Title: "Series", Slug: "series", Status: content.StatusDraft})
					case "autosave":
						_, err = s.Content().SaveAutosave(ctx, content.Autosave{PostID: post.ID, OwnerKey: "user:1", Snapshot: post, SourceVersion: post.Version, ExpiresAt: time.Now().Add(time.Hour)})
					case "navigation-items":
						_, err = s.Navigation().ReplaceItems(ctx, 1, navigation.Mutation{ExpectedVersion: 1}, nil)
					case "navigation-all":
						_, err = s.Navigation().ReplaceAll(ctx, navigation.RegistryMutation{}, nil)
					}
					done <- err
				}()
				if kind == "cancel" {
					cancel()
				}
				var observed error
				returned := false
				select {
				case observed = <-done:
					returned = true
				case <-time.After(250 * time.Millisecond):
				}
				s.gate.Unlock()
				if !returned {
					t.Error("cancelled request stayed behind media gate")
					select {
					case observed = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("gate did not recover")
					}
				}
				if !errors.Is(observed, ctx.Err()) {
					t.Error("cancellation lost", observed, ctx.Err())
				}
				if !reflect.DeepEqual(before, s.library.Snapshot()) {
					t.Error("cancelled request changed library")
				}
				if _, err = s.Report(t.Context(), item, Access{}, 0); err != nil {
					t.Fatal("gate not reusable", err)
				}
			})
		}
	}
}
