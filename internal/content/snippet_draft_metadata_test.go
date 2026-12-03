package content

import (
	"context"
	"errors"
	"testing"
)

func TestSnippetDraftMetadataAuthority(t *testing.T) {
	for _, kind := range []string{"memory", "file"} {
		for _, change := range []string{"allowed", "own", "foreign", "withdraw", "snippet-edit", "source-edit", "cancel", "identity", "missing-source", "missing-result"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				r, _, _, _ := snippetDraftAuthorityStore(t, kind)
				a, s, p, u := draftFixture(t, r)
				plan, err := r.PreviewSnippetDraft(t.Context(), u, a)
				if err != nil {
					t.Fatal(err)
				}
				request := draftConfirm(t, r, u, a)
				result, err := r.Submit(t.Context(), request)
				if err != nil {
					t.Fatal(err)
				}
				current := a
				var wantPreview, wantReceipt error
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				switch change {
				case "own":
					current.Manage = false
					current.WriteOwn = true
				case "foreign":
					current.Manage = false
					current.WriteOwn = true
					current.UserID = 99
					current.Identity = "user:99"
					a = current
					wantPreview = ErrNotFound
					wantReceipt = ErrSnippetPermission
				case "withdraw":
					_, err = r.WithdrawSnippet(ctx, s.ID, Mutation{ExpectedVersion: s.Version}, a)
					wantPreview = ErrNotFound
				case "snippet-edit":
					_, err = r.SaveSnippet(ctx, s.ID, Mutation{ExpectedVersion: s.Version}, SnippetInput{Title: "changed", ContentSource: "<p>new</p>", Visibility: SnippetShared}, a)
					wantPreview = ErrVersionConflict
				case "source-edit":
					_, err = r.ChangeStatus(ctx, p.ID, Mutation{ExpectedVersion: p.Version}, StatusTrash)
					wantPreview = ErrVersionConflict
				case "cancel":
					cancel()
					wantPreview = context.Canceled
					wantReceipt = context.Canceled
				case "identity":
					current.Actor = "different"
					wantPreview = ErrSnippetPermission
					wantReceipt = ErrSnippetPermission
				case "missing-source", "missing-result":
					id := p.ID
					if change == "missing-result" {
						id = result.Receipt.PostID
						wantReceipt = ErrSubmissionResultUnavailable
					} else {
						wantPreview = ErrNotFound
					}
					_, err = r.ChangeStatus(ctx, id, Mutation{ExpectedVersion: 1}, StatusTrash)
					if err == nil {
						_, err = r.BulkChangeStatus(ctx, BulkStatusChange{Items: []BulkMutation{{ID: id, ExpectedVersion: 2}}, Status: StatusTrash, Delete: true})
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				ctx = WithSnippetDraftAccess(ctx, func(context.Context) (SnippetAccess, error) { return current, nil })
				if err = r.CheckSnippetDraftPreview(ctx, plan, a); !errors.Is(err, wantPreview) {
					t.Fatalf("preview got %v, want %v", err, wantPreview)
				}
				if err = r.CheckSnippetDraftReceipt(ctx, result.Receipt.PostID, a); !errors.Is(err, wantReceipt) {
					t.Fatalf("receipt got %v, want %v", err, wantReceipt)
				}
			})
		}
	}
}
