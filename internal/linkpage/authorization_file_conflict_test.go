package linkpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Authorization may wait on another store. Keep the optimistic file check
// after that wait, including when returning an idempotent receipt.
func TestLinkPageFileConflictDuringAuthorization(t *testing.T) {
	for _, operation := range []string{"save_item", "replay"} {
		for _, boundary := range []string{"entry", "commit"} {
			t.Run(operation+"/"+boundary, func(t *testing.T) {
				s, now := linkPageAuthorityFixture(t, true)
				actor := Actor{ID: 1, Admin: true}
				cmd := Command{Action: "save_item", Key: "conflict-original-link", Version: 1, ExpectedUserID: 1, Item: &Item{Name: "Original link", URL: "https://example.com/", Enabled: true}}
				if operation == "replay" {
					if _, err := s.Apply(t.Context(), "authority", actor, cmd, now); err != nil {
						t.Fatal(err)
					}
				}
				before, _ := json.Marshal(s.boards)
				other, err := NewFileStore(s.path)
				if err != nil {
					t.Fatal(err)
				}
				checks := 0
				var published []byte
				ctx := WithWriteActor(t.Context(), func(context.Context) (Actor, error) {
					checks++
					at := 1
					if boundary == "commit" {
						at = 2
					}
					if checks != at {
						return actor, nil
					}
					concurrent := cmd
					concurrent.Key = "conflict-independent-link"
					concurrent.Version = other.boards["authority"].Version
					copyItem := *cmd.Item
					copyItem.Name = "Independent link"
					copyItem.URL = "https://independent.example.com/"
					concurrent.Item = &copyItem
					if _, err := other.Apply(t.Context(), "authority", actor, concurrent, now); err != nil {
						return Actor{}, err
					}
					published, err = os.ReadFile(s.path)
					return actor, err
				})
				result, err := s.Apply(ctx, "authority", actor, cmd, now)
				after, _ := json.Marshal(s.boards)
				if !errors.Is(err, ErrChanged) || result != (Result{}) || !bytes.Equal(before, after) {
					t.Error("stale write or receipt accepted", result, err)
				}
				disk, err := os.ReadFile(s.path)
				if err != nil || len(published) == 0 || !bytes.Equal(published, disk) {
					t.Error("independent write overwritten", err)
				}
				reloaded, err := NewFileStore(s.path)
				if err != nil {
					t.Fatal(err)
				}
				want, _ := json.Marshal(other.boards)
				got, _ := json.Marshal(reloaded.boards)
				if !bytes.Equal(want, got) {
					t.Error("restart lost independent write")
				}
				staged, err := filepath.Glob(filepath.Join(filepath.Dir(s.path), ".linkpage-*"))
				if err != nil || len(staged) != 0 {
					t.Error("temporary file retained", staged, err)
				}
			})
		}
	}
}
