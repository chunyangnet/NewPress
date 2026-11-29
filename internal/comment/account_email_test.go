package comment

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountCommentEmailValidation(t *testing.T) {
	for _, tc := range []struct {
		name, email string
		userID      int64
		valid       bool
	}{
		{"account_empty", "", 7, true},
		{"account_whitespace", " \t", 7, true},
		{"account_valid", "reader@example.test", 7, true},
		{"guest_valid", "reader@example.test", 0, true},
		{"guest_empty", "", 0, false},
		{"guest_whitespace", " \t", 0, false},
		{"account_invalid", "not-an-email", 7, false},
		{"account_bad_encoding", "reader\xff@example.test", 7, false},
		{"account_control", "reader\x00@example.test", 7, false},
		{"account_too_long", strings.Repeat("a", 321) + "@example.test", 7, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, createFields := NormalizeCreateInput(CreateInput{PostID: 1, UserID: tc.userID, AuthorName: "读者", AuthorEmail: tc.email, ContentSource: "[得意][笑哭][点赞]"})
			_, editFields := NormalizeEditInput(EditInput{AuthorName: "读者", AuthorEmail: tc.email, ContentSource: "编辑正文"}, tc.userID)
			for _, fields := range []map[string]string{createFields, editFields} {
				if (fields["author_email"] == "") != tc.valid {
					t.Fatalf("unexpected email validation: %v", fields)
				}
			}
		})
	}
}

func TestAccountCommentWithoutEmailLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "comments.json")
	store, err := NewFileStore(path, false)
	if err != nil {
		t.Fatal(err)
	}
	original, err := store.Create(t.Context(), CreateInput{PostID: 1, UserID: 7, AuthorName: "读者", ContentSource: "[得意][笑哭][点赞]", Status: StatusPending})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := store.Edit(t.Context(), original.ID, Mutation{ExpectedVersion: original.Version, Actor: "editor"}, EditInput{AuthorName: original.AuthorName, ContentSource: "编辑后仍然没有邮箱"})
	if err != nil {
		t.Fatal(err)
	}
	withEmail, err := store.Edit(t.Context(), original.ID, Mutation{ExpectedVersion: edited.Version, Actor: "editor"}, EditInput{AuthorName: original.AuthorName, AuthorEmail: "reader@example.test", ContentSource: "补填邮箱"})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.RestoreRevision(t.Context(), original.ID, 1, Mutation{ExpectedVersion: withEmail.Version, Actor: "editor"})
	if err != nil || restored.AuthorEmail != "" || restored.ContentSource != original.ContentSource {
		t.Fatal(restored, err)
	}
	approved, err := store.ChangeStatus(t.Context(), original.ID, Mutation{ExpectedVersion: restored.Version, Actor: "editor"}, StatusApproved)
	if err != nil {
		t.Fatal(err)
	}
	store, err = NewFileStore(path, false)
	if err != nil {
		t.Fatal("email-less comments or revisions failed reload", err)
	}
	loaded, err := store.Get(t.Context(), original.ID)
	if err != nil || loaded != approved || loaded.UserID != 7 || loaded.AuthorEmail != "" {
		t.Fatal(loaded, err)
	}
	revisions, err := store.ListRevisions(t.Context(), original.ID, 20)
	if err != nil || len(revisions) != 3 {
		t.Fatal(revisions, err)
	}

	guest, err := store.Create(t.Context(), CreateInput{PostID: 1, AuthorName: "访客", AuthorEmail: "guest@example.test", ContentSource: "访客评论"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Edit(t.Context(), guest.ID, Mutation{ExpectedVersion: guest.Version, Actor: "editor"}, EditInput{AuthorName: guest.AuthorName, ContentSource: guest.ContentSource})
	if FieldErrors(err)["author_email"] == "" {
		t.Fatal("guest email requirement was lost", err)
	}
}
