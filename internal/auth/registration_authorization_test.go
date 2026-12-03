package auth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileRegistrationCommitAuthorization(t *testing.T) {
	hash, err := HashPassword("Registration commit file fixture 2026")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"create", "bind", "redeem"} {
		t.Run(operation, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "users.json")
			store, err := NewFileUserStore(path)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			if err = store.EnsureRoles(ctx, BuiltInRoles()); err != nil {
				t.Fatal(err)
			}
			input := UserInput{Username: "original", DisplayName: "Original", RoleSlugs: []string{"subscriber"}, OAuthProvider: "github", ExternalKey: RegistrationCodeHash("original-subject")}
			existing, err := store.CreateUser(ctx, UserMutation{}, input, hash)
			if err != nil {
				t.Fatal(err)
			}
			var write func(context.Context) (User, error)
			switch operation {
			case "create":
				write = func(bound context.Context) (User, error) {
					return store.CreateUser(bound, UserMutation{}, UserInput{Username: "new-user", RoleSlugs: []string{"subscriber"}}, hash)
				}
			case "bind":
				input.DisplayName = "Changed"
				write = func(bound context.Context) (User, error) {
					return store.BindRegistration(bound, existing.ID, existing.Version, input, "")
				}
			case "redeem":
				now := time.Now()
				_, token, err := NewAccessToken(AccessInvite, "commit@example.test", now)
				if err != nil {
					t.Fatal(err)
				}
				if err = store.IssueAccess(ctx, token, "test"); err != nil {
					t.Fatal(err)
				}
				write = func(bound context.Context) (User, error) {
					return store.RedeemAccess(bound, token.Hash, token.Kind, UserInput{Username: "invited-user"}, hash, now)
				}
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			denied := errors.New("synthetic registration policy revoked")
			calls := 0
			limited, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if _, err = write(WithWriteAuthorization(limited, func(bound context.Context) error {
				calls++
				if _, err := store.GetUser(bound, existing.ID); err != nil {
					return err
				}
				return denied
			})); !errors.Is(err, denied) || calls != 1 {
				t.Fatal("authorization not applied inside file write", calls, err)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("denied write changed durable file", err)
			}
			users, err := store.ListUsers(ctx, UserQuery{})
			if err != nil || users.Total != 1 {
				t.Fatal("denied write published candidate", users.Total, err)
			}
			calls = 0
			if _, err = write(WithWriteAuthorization(limited, func(bound context.Context) error {
				calls++
				_, err := store.GetUser(bound, existing.ID)
				return err
			})); err != nil || calls != 1 {
				t.Fatal("authorized retry failed", calls, err)
			}
		})
	}
}
