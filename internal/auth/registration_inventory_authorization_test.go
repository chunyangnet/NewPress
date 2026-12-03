package auth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

func inventoryAuthorityMutation(operation string, code RegistrationCode) RegistrationCodeMutation {
	input := RegistrationCodeMutation{Action: operation, Rules: RegistrationCodeRules{Enabled: true, MaxUses: 3}}
	switch operation {
	case "create":
		input.Codes = []string{"INVENTORY-ADDED"}
	case "generate":
		input.Generator = RegistrationCodeGenerator{Count: 2, Prefix: "INVENTORY-", Length: 12, Charset: "friendly", Group: 4}
	case "update", "delete":
		input.Targets = []RegistrationCodeTarget{{ID: code.ID, Version: code.Version}}
		if operation == "update" {
			note := "updated inventory"
			input.Patch.Note = &note
		}
	}
	return input
}

func TestFileRegistrationInventoryAuthorizationAfterWaits(t *testing.T) {
	const password = "Inventory file authority password 2026"
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	for _, boundary := range []string{"user", "audit"} {
		for _, operation := range []string{"create", "generate", "update", "delete"} {
			for _, outcome := range []string{"revoked", "allowed"} {
				t.Run(boundary+"/"+operation+"/"+outcome, func(t *testing.T) {
					f := newReferralAuditFixture(t, hash, "generate")
					now := time.Now().UTC().Truncate(time.Second)
					codes, err := f.store.MutateRegistrationCodes(t.Context(), RegistrationCodeMutation{Action: "create", Codes: []string{"INVENTORY-ORIGINAL"}, Rules: RegistrationCodeRules{Enabled: true, MaxUses: 3}}, "fixture", now)
					if err != nil {
						t.Fatal(err)
					}
					input := inventoryAuthorityMutation(operation, codes[0])
					m, err := NewWithContext(t.Context(), Config{Users: f.store, Sessions: NewMemorySessionStore()})
					if err != nil {
						t.Fatal(err)
					}
					token, _, err := m.AuthenticateContext(t.Context(), "inventory-lock", f.user.Username, password)
					if err != nil {
						t.Fatal(err)
					}
					before, disk, journal := registrationFileState(t, f.store), authReadBytes(t, f.userPath), authReadBytes(t, f.auditPath)
					ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
					defer cancel()
					ctx = WithWriteAuthorization(ctx, func(bound context.Context) error {
						if !bytes.Equal(before, registrationFileState(t, f.store)) {
							t.Error("check saw published candidate")
						}
						_, err := m.ResolveSession(bound, token)
						return err
					})
					var release func()
					var blockerDone chan error
					if boundary == "user" {
						f.store.mu.Lock()
						release = f.store.mu.Unlock
					} else {
						entered, unblock := make(chan struct{}), make(chan struct{})
						blockerDone = make(chan error, 1)
						path := filepath.Join(filepath.Dir(f.userPath), "blocker.json")
						go func() {
							_, err := f.store.audit.ApplyFile(audit.FactNavigation, audit.Event{Action: "navigation.updated", ObjectType: "menu", ObjectID: "inventory-fixture", Actor: "test"}, []byte("{}"), path, func() error {
								close(entered)
								<-unblock
								return os.WriteFile(path, []byte("{}"), 0600)
							})
							blockerDone <- err
						}()
						select {
						case <-entered:
						case <-ctx.Done():
							t.Fatal(ctx.Err())
						}
						release = func() { close(unblock) }
					}
					held := true
					defer func() {
						if held {
							release()
						}
					}()
					started, done := make(chan string, 1), make(chan error, 1)
					go func() {
						buf := make([]byte, 80)
						n := runtime.Stack(buf, false)
						started <- strings.Fields(string(buf[:n]))[1]
						_, err := f.store.MutateRegistrationCodes(ctx, input, "authority", now)
						done <- err
					}()
					id := <-started
					if boundary == "user" {
						waitAuthStoreLock(t, id)
					} else {
						waitReferralBoundary(t, id, "(*Ledger).ApplyFileCheckedContext")
					}
					if outcome == "revoked" {
						if err := m.RevokeSessionContext(t.Context(), token); err != nil {
							t.Fatal(err)
						}
					}
					release()
					held = false
					if blockerDone != nil {
						if err := <-blockerDone; err != nil {
							t.Fatal(err)
						}
					}
					select {
					case err = <-done:
					case <-ctx.Done():
						t.Fatal("locked user check deadlocked", ctx.Err())
					}
					if outcome == "revoked" {
						if !errors.Is(err, ErrSessionNotFound) {
							t.Error("revoked waiter accepted", err)
						}
						if !bytes.Equal(before, registrationFileState(t, f.store)) || !bytes.Equal(disk, authReadBytes(t, f.userPath)) {
							t.Error("rejected operation changed inventory")
						}
						if bytes.Count(journal, []byte("registration_codes.")) != bytes.Count(authReadBytes(t, f.auditPath), []byte("registration_codes.")) {
							t.Error("rejected operation wrote audit")
						}
					} else if err != nil {
						t.Fatal("authorized waiter rejected", err)
					}
					current, err := f.store.ListRegistrationCodes(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if outcome == "allowed" {
						want := 1
						if operation == "create" {
							want = 2
						} else if operation == "generate" {
							want = 3
						} else if operation == "delete" {
							want = 0
						}
						if len(current) != want {
							t.Error("authorized operation count", len(current), want)
						}
						if operation == "update" && current[0].Note != "updated inventory" {
							t.Error("authorized update lost")
						}
					}
					reopened, err := NewFileUserStore(f.userPath)
					if err != nil {
						t.Fatal(err)
					}
					persisted, err := reopened.ListRegistrationCodes(t.Context())
					if err != nil || !reflect.DeepEqual(current, persisted) {
						t.Fatal("disk and memory differ", err)
					}
					if err := f.store.audit.ResolvePaths(map[string]string{audit.FactUsers: f.userPath}); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}
