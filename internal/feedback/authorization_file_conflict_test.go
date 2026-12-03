package feedback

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
func TestFeedbackFileConflictDuringAuthorization(t *testing.T) {
	for _, operation := range []string{"submit", "replay"} {
		for _, boundary := range []string{"entry", "commit"} {
			t.Run(operation+"/"+boundary, func(t *testing.T) {
				s, now := feedbackAuthorityFixture(t, true)
				actor := Actor{ID: 1, Admin: true}
				cmd := Command{Action: "submit", Key: "conflict-original-submit", Version: 1, Title: "Original feedback", Body: "Original body", Kind: "issue"}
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
					concurrent.Key, concurrent.Title = "conflict-independent-submit", "Independent feedback"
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
				staged, err := filepath.Glob(filepath.Join(filepath.Dir(s.path), ".feedback-*"))
				if err != nil || len(staged) != 0 {
					t.Error("temporary file retained", staged, err)
				}
			})
		}
	}
}
