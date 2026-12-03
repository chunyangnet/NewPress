package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/comment"
)

func TestCommentCommitAuthorizationTransaction(t *testing.T) {
	for _, outcome := range []string{"allowed", "denied", "cancel-in-check", "already-canceled", "commit-error", "trusted"} {
		t.Run(outcome, func(t *testing.T) {
			pool, other := &pgxpool.Pool{}, &pgxpool.Pool{}
			tx := &currencyAuthorizationTx{}
			denied, commitErr := errors.New("revoked comment actor"), errors.New("commit failed")
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks, ctx := 0, parent
			if outcome != "trusted" {
				ctx = comment.WithWriteAuthorization(parent, func(bound context.Context) error {
					checks++
					child, stop := context.WithTimeout(bound, time.Second)
					defer stop()
					if authorizationQueries(child, pool) != tx || authorizationQueries(child, other) != other {
						t.Error("guard selected wrong transaction or database")
					}
					// Exercise the real session and user repositories through the
					// guard context, without a second pool connection.
					if _, err := NewSessionRepository(pool).Get(child, "token-digest"); err != nil {
						t.Error(err)
					}
					if _, err := NewUserRepository(pool).GetUser(child, 17); err != nil {
						t.Error(err)
					}
					if outcome == "denied" {
						return denied
					}
					if outcome == "cancel-in-check" {
						cancel()
					}
					return nil
				})
			}
			if outcome == "already-canceled" {
				cancel()
			}
			if outcome == "commit-error" {
				tx.commitErr = commitErr
			}
			err := commitCommentWrite(ctx, pool, tx)
			wantCommits, wantChecks := 1, 1
			var want error
			switch outcome {
			case "denied":
				wantCommits, want = 0, denied
			case "cancel-in-check":
				wantCommits, want = 0, context.Canceled
			case "already-canceled":
				wantCommits, wantChecks, want = 0, 0, context.Canceled
			case "commit-error":
				want = commitErr
			case "trusted":
				wantChecks = 0
			}
			if !errors.Is(err, want) || tx.commits != wantCommits || checks != wantChecks {
				t.Fatalf("commit=%d checks=%d error=%v", tx.commits, checks, err)
			}
			if checks > 0 && (tx.rows != 2 || tx.queries != 1) {
				t.Fatal("session or role reads did not use the transaction", tx.rows, tx.queries)
			}
			if authorizationQueries(ctx, pool) != pool {
				t.Error("transaction escaped callback scope")
			}
		})
	}
}
