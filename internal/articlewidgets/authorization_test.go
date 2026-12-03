package articlewidgets

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/virtualcurrency"
)

type authorizationLedger struct {
	*recordingLedger
	afterSettings, afterBalance, afterTransfer func()
}

func (l *authorizationLedger) Settings(ctx context.Context) (virtualcurrency.Settings, error) {
	c, err := l.recordingLedger.Settings(ctx)
	if l.afterSettings != nil {
		l.afterSettings()
	}
	return c, err
}
func (l *authorizationLedger) Balance(ctx context.Context, id int64) (int64, error) {
	b, err := l.recordingLedger.Balance(ctx, id)
	if l.afterBalance != nil {
		l.afterBalance()
	}
	return b, err
}
func (l *authorizationLedger) Transfer(ctx context.Context, in virtualcurrency.TransferInput) (virtualcurrency.TransferResult, error) {
	r, err := l.recordingLedger.Transfer(ctx, in)
	if l.afterTransfer != nil {
		l.afterTransfer()
	}
	return r, err
}

func TestWriteAuthorizationMutationBoundaries(t *testing.T) {
	denied := errors.New("authorization revoked")
	for _, backend := range []string{"memory", "file"} {
		for _, at := range []string{"store-wait", "vote-persist", "settings", "balance", "new-intent", "existing-intent", "committed-receipt", "cancel"} {
			t.Run(backend+"/"+at, func(t *testing.T) {
				path := ""
				if backend == "file" {
					path = filepath.Join(t.TempDir(), "widgets")
				}
				s := NewStore(path)
				ledger := &authorizationLedger{recordingLedger: &recordingLedger{}}
				c := example("redpacket")
				c.Amount = "2"
				c.Count = 2
				if at == "store-wait" || at == "vote-persist" || at == "cancel" {
					c = example("poll")
				}
				if at == "new-intent" || at == "existing-intent" || at == "committed-receipt" {
					if err := s.Activate(t.Context(), 1, 1, c, ledger, true); err != nil {
						t.Fatal(err)
					}
				}
				if at == "existing-intent" {
					ledger.timeout = true
					if _, err := s.Claim(t.Context(), 1, 1, 2, c, ledger); !errors.Is(err, context.DeadlineExceeded) {
						t.Fatal(err)
					}
				}
				revoked := false
				checks := 0
				base, cancel := context.WithCancel(t.Context())
				defer cancel()
				ctx := WithWriteAuthorization(base, func(context.Context) error {
					checks++
					if at == "cancel" {
						cancel()
					}
					if revoked || (at == "vote-persist" || at == "new-intent" || at == "existing-intent") && checks == 2 {
						return denied
					}
					return nil
				})
				var err error
				switch at {
				case "store-wait":
					if err := checkWriteAuthorization(ctx); err != nil {
						t.Fatal(err)
					}
					s.mu.Lock()
					done := make(chan error, 1)
					go func() { _, err := s.Vote(ctx, 1, 1, c, "u:2", 1); done <- err }()
					revoked = true
					s.mu.Unlock()
					err = <-done
				case "vote-persist", "cancel":
					_, err = s.Vote(ctx, 1, 1, c, "u:2", 1)
				case "settings", "balance":
					if at == "settings" {
						ledger.afterSettings = func() { revoked = true }
					} else {
						ledger.afterBalance = func() { revoked = true }
					}
					err = s.Activate(ctx, 1, 1, c, ledger, true)
				default:
					if at == "committed-receipt" {
						ledger.afterTransfer = func() { revoked = true }
					}
					_, err = s.Claim(ctx, 1, 1, 2, c, ledger)
				}
				want := denied
				if at == "cancel" {
					want = context.Canceled
				}
				if at == "committed-receipt" {
					want = nil
				}
				if !errors.Is(err, want) {
					t.Fatalf("boundary=%s err=%v want=%v", at, err, want)
				}
				current := s
				if path != "" {
					current = NewStore(path)
				}
				state, err := current.State(t.Context(), 1, 1, c, "u:2")
				if err != nil {
					t.Fatal(err)
				}
				switch at {
				case "committed-receipt":
					if state.Claimed != 1 || state.Pending != 0 || ledger.calls != 1 {
						t.Fatal("committed receipt lost", state, ledger.calls)
					}
					if _, err := current.Claim(ctx, 1, 1, 2, c, ledger); !errors.Is(err, denied) {
						t.Fatal("revoked replay accepted", err)
					}
					revoked = false
					if _, err := current.Claim(ctx, 1, 1, 2, c, ledger); err != nil || ledger.calls != 1 {
						t.Fatal("receipt replay transferred twice", err, ledger.calls)
					}
				case "existing-intent":
					if state.Pending != 1 || state.Claimed != 0 || ledger.calls != 1 {
						t.Fatal("older ambiguous intent was removed", state, ledger.calls)
					}
					if _, err := current.Claim(t.Context(), 1, 1, 2, c, ledger); err != nil || ledger.calls != 1 {
						t.Fatal("older receipt failed to recover", err, ledger.calls)
					}
				case "new-intent":
					if state.Pending != 0 || state.Claimed != 0 || ledger.calls != 0 {
						t.Fatal("unattempted intent was retained or sent", state, ledger.calls)
					}
				default:
					if state.Total != 0 || state.Active || ledger.calls != 0 {
						t.Fatal("denied mutation persisted", state, ledger.calls)
					}
				}
			})
		}
	}
}
