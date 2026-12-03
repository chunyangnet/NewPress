package recognition

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/virtualcurrency"
)

type revokeBadgeBackend struct {
	Backend
	revoke func()
}

func (b revokeBadgeBackend) Update(ctx context.Context, fn func(*State) error) error {
	return b.Backend.Update(ctx, func(st *State) error {
		if err := fn(st); err != nil {
			return err
		}
		b.revoke()
		return nil
	})
}

func TestRedeemBadgeRechecksAuthorizationBeforePublication(t *testing.T) {
	for _, storage := range []string{"memory", "file"} {
		for _, badge := range []struct{ kind, key string }{{"title", "contributor"}, {"medal", "original"}} {
			t.Run(storage+"/"+badge.kind, func(t *testing.T) {
				path := ""
				if storage == "file" {
					path = filepath.Join(t.TempDir(), "recognition.json")
				}
				backend, err := NewFileBackend(path)
				if err != nil {
					t.Fatal(err)
				}
				if err = backend.Update(t.Context(), func(*State) error { return nil }); err != nil {
					t.Fatal(err)
				}
				revoked := false
				denied := errors.New("redemption actor revoked")
				ctx := virtualcurrency.WithWriteAuthorization(t.Context(), func(context.Context) error {
					if revoked {
						return denied
					}
					return nil
				})
				s := &Service{Backend: revokeBadgeBackend{Backend: backend, revoke: func() { revoked = true }}}
				request := "redeem-authorization-" + badge.kind
				receipt := BadgeReceipt{UserID: 2, ActorID: 1, Kind: badge.kind, Key: badge.key}
				if err = s.RedeemBadge(ctx, request, receipt); !errors.Is(err, denied) {
					t.Errorf("revoked badge write: %v", err)
				}
				check := func(b Backend, granted bool) {
					t.Helper()
					st, err := b.Read(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					count := 0
					if granted {
						count = 1
					}
					identity := st.Identity(receipt.UserID)
					if len(identity.Grants) != count || len(identity.History) != count || len(st.Redemptions) != count {
						t.Errorf("granted=%v: identity=%+v receipts=%v", granted, identity, st.Redemptions)
					}
				}
				check(backend, false)
				if path != "" {
					reopened, err := NewFileBackend(path)
					if err != nil {
						t.Fatal(err)
					}
					check(reopened, false)
				}
				// Restored authority can retry the same request exactly once.
				revoked, s.Backend = false, backend
				for range 2 {
					if err = s.RedeemBadge(ctx, request, receipt); err != nil {
						t.Fatal(err)
					}
				}
				check(backend, true)
			})
		}
	}
}
