package comment

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileCommentVersionExhaustion(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "comments.json")
	store, err := NewFileStore(path, false)
	if err != nil {
		t.Fatal(err)
	}
	input := CreateInput{PostID: 1, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "First", Status: StatusPending}
	other, err := store.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	item, err := store.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	edit := EditInput{AuthorName: item.AuthorName, AuthorEmail: item.AuthorEmail, ContentSource: "Second"}
	item, err = store.Edit(ctx, item.ID, Mutation{ExpectedVersion: 1, Actor: "Editor"}, edit)
	if err != nil {
		t.Fatal(err)
	}
	item.Version = math.MaxInt64 - 1
	store.items[item.ID] = item
	if err := store.persistLocked(store.items, store.revisions, store.nextID, store.updatedAt, nil); err != nil {
		t.Fatal(err)
	}
	store, err = NewFileStore(path, false)
	if err != nil {
		t.Fatal(err)
	}
	item, err = store.ChangeStatus(ctx, item.ID, Mutation{ExpectedVersion: item.Version}, StatusSpam)
	if err != nil || item.Version != math.MaxInt64 {
		t.Fatalf("last increment: %v, %v", item.Version, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := Mutation{Actor: "Editor", ExpectedVersion: item.Version}
	if got, err := store.Edit(ctx, item.ID, m, edit); err != nil || got.Version != item.Version {
		t.Fatalf("unchanged edit: %d, %v", got.Version, err)
	}
	edit.ContentSource = "Third"
	if _, err := store.Edit(ctx, item.ID, m, edit); !errors.Is(err, ErrVersionConflict) {
		t.Errorf("edit: %v", err)
	}
	if _, err := store.RestoreRevision(ctx, item.ID, 1, m); !errors.Is(err, ErrVersionConflict) {
		t.Errorf("restore: %v", err)
	}
	if _, err := store.ChangeStatus(ctx, item.ID, m, StatusApproved); !errors.Is(err, ErrVersionConflict) {
		t.Errorf("moderation: %v", err)
	}
	if _, err := store.BulkChangeStatus(ctx, BulkStatusChange{Status: StatusApproved, Items: []BulkMutation{{ID: other.ID, ExpectedVersion: other.Version}, {ID: item.ID, ExpectedVersion: item.Version}}}); !errors.Is(err, ErrVersionConflict) {
		t.Errorf("bulk moderation: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Errorf("failed mutation changed file: %v", err)
	}
	restored, err := NewFileStore(path, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := restored.Get(ctx, item.ID)
	if err != nil || got.Version != item.Version || got.Status != StatusSpam {
		t.Errorf("persisted comment: version=%d status=%s err=%v", got.Version, got.Status, err)
	}
}

func TestFileCommentIDExhaustionPreservesReceipt(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "comments.json")
	store, err := NewFileStore(path, false)
	if err != nil {
		t.Fatal(err)
	}
	store.nextID = math.MaxInt64 - 1
	input := CreateInput{PostID: 1, AuthorName: "Reader", AuthorEmail: "reader@example.test", ContentSource: "Last", Status: StatusPending}
	request := Submission{Key: strings.Repeat("a", 64), Fingerprint: strings.Repeat("b", 64), Input: input}
	issued, err := store.CreateOnce(ctx, request)
	if err != nil || issued.Receipt.CommentID != math.MaxInt64-1 {
		t.Fatalf("last usable ID: %+v, %v", issued, err)
	}
	store, err = NewFileStore(path, false)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, input); err == nil {
		t.Error("create succeeded without a representable next ID")
	}
	if _, err := store.Reply(ctx, ReplyInput{ParentID: issued.Receipt.CommentID, ExpectedParentVersion: 1, AuthorName: "Staff", AuthorEmail: "staff@example.test", Actor: "Editor", ContentSource: "reply"}); err == nil {
		t.Error("reply succeeded without a representable next ID")
	}
	fresh := request
	fresh.Key = strings.Repeat("c", 64)
	if _, err := store.CreateOnce(ctx, fresh); err == nil {
		t.Error("new request succeeded without a representable next ID")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Errorf("failed allocation changed file: %v", err)
	}
	restored, err := NewFileStore(path, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if result, err := restored.CreateOnce(ctx, request); err != nil || !result.Replayed || result.Receipt != issued.Receipt {
		t.Errorf("existing receipt: %+v, %v", result, err)
	}
	if _, err := restored.FindSubmission(ctx, fresh.Key, fresh.Fingerprint); !errors.Is(err, ErrNotFound) {
		t.Errorf("failed creation left a receipt: %v", err)
	}
}
