package database

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/virtualcurrency"
)

type currencyAuthorizationTx struct {
	pgx.Tx
	commits, queries, rows, execs int
	commitErr, queryErr           error
	tag                           string
}

func (tx *currencyAuthorizationTx) Commit(context.Context) error { tx.commits++; return tx.commitErr }
func (tx *currencyAuthorizationTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	tx.execs++
	return pgconn.NewCommandTag(tx.tag), tx.queryErr
}
func (tx *currencyAuthorizationTx) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	tx.rows++
	return currencyAuthorizationRow{sql: sql, err: tx.queryErr}
}
func (tx *currencyAuthorizationTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	tx.queries++
	return currencyAuthorizationRows{}, tx.queryErr
}

type currencyAuthorizationRows struct{ pgx.Rows }

func (currencyAuthorizationRows) Next() bool { return false }
func (currencyAuthorizationRows) Close()     {}
func (currencyAuthorizationRows) Err() error { return nil }

type currencyAuthorizationRow struct {
	sql string
	err error
}

func (row currencyAuthorizationRow) Scan(dest ...any) error {
	if row.err != nil {
		return row.err
	}
	for _, value := range dest {
		target := reflect.ValueOf(value).Elem()
		target.Set(reflect.Zero(target.Type()))
	}
	if strings.Contains(row.sql, "SELECT EXISTS") {
		*dest[0].(*bool) = true
	}
	if strings.Contains(row.sql, "FROM np_sessions WHERE id=") && len(dest) > 1 {
		digest := strings.Repeat("A", 43)
		*dest[0].(*string), *dest[1].(*int64), *dest[2].(*string) = digest, 17, "guarded-user"
		*dest[5].(*string), *dest[6].(*string) = digest, digest
		now := time.Now().UTC()
		*dest[7].(*time.Time), *dest[8].(*time.Time), *dest[9].(*time.Time) = now, now, now.Add(time.Hour)
	}
	if strings.Contains(row.sql, "FROM np_users u WHERE") {
		*dest[0].(*int64) = 17
		*dest[5].(*string) = auth.UserStatusActive
	}
	return nil
}

func TestCurrencyCommitAuthorizationTransaction(t *testing.T) {
	for _, outcome := range []string{"allowed", "denied", "cancel-in-check", "already-canceled", "commit-error", "trusted"} {
		t.Run(outcome, func(t *testing.T) {
			pool, other := &pgxpool.Pool{}, &pgxpool.Pool{}
			tx := &currencyAuthorizationTx{}
			denied := errors.New("revoked currency actor")
			commitErr := errors.New("commit failed")
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks := 0
			ctx := parent
			if outcome != "trusted" {
				ctx = virtualcurrency.WithWriteAuthorization(parent, func(bound context.Context) error {
					checks++
					child, stop := context.WithTimeout(bound, time.Second)
					defer stop()
					if authorizationQueries(child, pool) != tx {
						t.Error("guard lost its transaction across derived context")
					}
					if authorizationQueries(child, other) != other {
						t.Error("guard reused a different database transaction")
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
			err := commitCurrencyWrite(ctx, pool, tx)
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
			if authorizationQueries(ctx, pool) != pool {
				t.Error("transaction escaped the callback scope")
			}
		})
	}
}

func TestCurrencyAuthorizationRepositoriesReuseTransaction(t *testing.T) {
	for _, operation := range []string{"session-get", "session-touch-updated", "session-touch-live", "session-delete", "user-and-roles"} {
		for _, fail := range []bool{false, true} {
			name := operation + "/success"
			if fail {
				name = operation + "/failure"
			}
			t.Run(name, func(t *testing.T) {
				pool := &pgxpool.Pool{}
				tx := &currencyAuthorizationTx{tag: "UPDATE 0"}
				if operation == "session-touch-updated" {
					tx.tag = "UPDATE 1"
				}
				queryErr := errors.New("transaction query failed")
				if fail {
					tx.queryErr = queryErr
				}
				ctx := virtualcurrency.WithWriteAuthorization(t.Context(), func(bound context.Context) error {
					sessions := NewSessionRepository(pool)
					switch operation {
					case "session-get":
						_, err := sessions.Get(bound, "token-digest")
						return err
					case "session-touch-updated", "session-touch-live":
						return sessions.Touch(bound, "token-digest", time.Now(), time.Hour)
					case "session-delete":
						return sessions.Delete(bound, "token-digest")
					case "user-and-roles":
						_, err := NewUserRepository(pool).GetUser(bound, 17)
						return err
					}
					return nil
				})
				err := checkCurrencyWrite(ctx, pool, tx)
				if fail {
					if !errors.Is(err, queryErr) {
						t.Fatalf("lost repository error: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				if tx.rows+tx.execs+tx.queries == 0 {
					t.Fatal("authorization did not use transaction")
				}
				if operation == "user-and-roles" && !fail && (tx.rows != 1 || tx.queries != 1) {
					t.Fatal("role hydration did not share the transaction")
				}
				if operation == "session-touch-live" && !fail && (tx.rows != 1 || tx.execs != 1) {
					t.Fatal("session liveness recheck did not share the transaction")
				}
			})
		}
	}
}
