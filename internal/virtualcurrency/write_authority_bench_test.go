package virtualcurrency

import (
	"context"
	"path/filepath"
	"testing"

	"newpress.local/newpress/internal/auth"
)

// This isolates ledger bookkeeping. The bound callback is a no-op; it does not
// measure session/user I/O, HTTP latency, or storage fsync throughput.
func BenchmarkCurrencySettingsWriteAuthorization(b *testing.B) {
	for _, guarded := range []bool{false, true} {
		name := "trusted"
		if guarded {
			name = "bound-noop"
		}
		b.Run(name, func(b *testing.B) {
			s, err := NewFileStore("")
			if err != nil {
				b.Fatal(err)
			}
			cfg := DefaultSettings()
			ctx := context.Background()
			if guarded {
				ctx = WithWriteAuthorization(ctx, func(context.Context) error { return nil })
			}
			b.ReportAllocs()
			for b.Loop() {
				cfg, err = s.UpdateSettings(ctx, cfg.Version, cfg)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Measure the actual principal refresh cost separately from HTTP setup and
// password verification. Both stages use the same synthetic persistent user.
func BenchmarkCurrencySessionWriteAuthorization(b *testing.B) {
	for _, backend := range []string{"memory", "file"} {
		for _, guarded := range []bool{false, true} {
			mode := "trusted"
			if guarded {
				mode = "bound-session"
			}
			b.Run(backend+"/"+mode, func(b *testing.B) {
				root := b.TempDir()
				userPath, sessionPath, ledgerPath := "", "", ""
				if backend == "file" {
					userPath = filepath.Join(root, "users.json")
					sessionPath = filepath.Join(root, "sessions")
					ledgerPath = filepath.Join(root, "currency.json")
				}
				users, err := auth.NewFileUserStore(userPath)
				if err != nil {
					b.Fatal(err)
				}
				var sessions auth.SessionStore = auth.NewMemorySessionStore()
				if backend == "file" {
					sessions, err = auth.NewFileSessionStore(sessionPath)
					if err != nil {
						b.Fatal(err)
					}
				}
				hash, err := auth.HashPassword("Currency authority benchmark password")
				if err != nil {
					b.Fatal(err)
				}
				manager, err := auth.NewWithContext(context.Background(), auth.Config{Username: "benchmark-owner", PasswordHash: hash, Users: users, Sessions: sessions})
				if err != nil {
					b.Fatal(err)
				}
				token, _, err := manager.AuthenticateContext(context.Background(), "authority-benchmark", "benchmark-owner", "Currency authority benchmark password")
				if err != nil {
					b.Fatal(err)
				}
				store, err := NewFileStore(ledgerPath)
				if err != nil {
					b.Fatal(err)
				}
				cfg := DefaultSettings()
				ctx := context.Background()
				if guarded {
					ctx = WithWriteAuthorization(ctx, func(ctx context.Context) error {
						_, err := manager.ResolveSession(ctx, token)
						return err
					})
				}
				b.ReportAllocs()
				for b.Loop() {
					cfg, err = store.UpdateSettings(ctx, cfg.Version, cfg)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
