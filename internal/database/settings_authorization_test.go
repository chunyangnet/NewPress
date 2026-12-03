package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/settingswrite"
)

func TestSettingsTransactionAuthority(t *testing.T) {
	for _, outcome := range []string{"allowed", "after-write", "cancel-after-write", "already-cancelled", "conflict", "commit-error", "statement-error", "trusted"} {
		t.Run(outcome, func(t *testing.T) {
			pool, other := &pgxpool.Pool{}, &pgxpool.Pool{}
			tx := &currencyAuthorizationTx{tag: "UPDATE 1"}
			denied, storeErr := errors.New("revoked settings actor"), errors.New("storage failed")
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks, ctx := 0, parent
			if outcome != "trusted" {
				ctx = settingswrite.WithAccess(parent, func(bound context.Context) error {
					checks++
					child, stop := context.WithTimeout(bound, time.Second)
					defer stop()
					if authorizationQueries(child, pool) != tx || authorizationQueries(child, other) != other {
						t.Error("wrong connection selected")
					}
					if outcome != "statement-error" {
						if _, err := NewSessionRepository(pool).Get(child, "token"); err != nil {
							t.Error(err)
						}
						if _, err := NewUserRepository(pool).GetUser(child, 17); err != nil {
							t.Error(err)
						}
					}
					if outcome == "after-write" && tx.execs > 0 {
						return denied
					}
					if outcome == "cancel-after-write" && tx.execs > 0 {
						cancel()
					}
					return nil
				})
			}
			if outcome == "already-cancelled" {
				cancel()
			}
			if outcome == "conflict" {
				tx.tag = "UPDATE 0"
			}
			if outcome == "commit-error" {
				tx.commitErr = storeErr
			}
			if outcome == "statement-error" {
				tx.queryErr = storeErr
			}
			saved, err := applySettingsWrite(ctx, pool, tx, "UPDATE settings")
			wantCommits, wantChecks, wantWrites, wantSaved := 1, 1, 1, true
			var want error
			switch outcome {
			case "after-write":
				wantCommits, wantSaved, want = 0, false, denied
			case "cancel-after-write":
				wantCommits, wantSaved, want = 0, false, context.Canceled
			case "already-cancelled":
				wantCommits, wantChecks, wantWrites, wantSaved, want = 0, 0, 0, false, context.Canceled
			case "conflict":
				wantSaved = false
			case "commit-error":
				wantSaved, want = false, storeErr
			case "statement-error":
				wantCommits, wantChecks, wantSaved, want = 0, 0, false, storeErr
			case "trusted":
				wantChecks = 0
			}
			if saved != wantSaved || !errors.Is(err, want) || tx.commits != wantCommits || checks != wantChecks || tx.execs != wantWrites {
				t.Fatalf("saved=%v err=%v commits=%d checks=%d writes=%d", saved, err, tx.commits, checks, tx.execs)
			}
			if authorizationQueries(ctx, pool) != pool {
				t.Error("transaction escaped callback")
			}
		})
	}
}
