package database

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/settingswrite"
)

func execSettingsWrite(ctx context.Context, pool *pgxpool.Pool, query string, args ...any) (bool, error) {
	if err := settingswrite.Check(ctx); err != nil {
		return false, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	return applySettingsWrite(ctx, pool, tx, query, args...)
}

// The statement may wait for a row lock. Check again before committing its
// staged write; session and account reads reuse this transaction's connection.
func applySettingsWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx, query string, args ...any) (bool, error) {
	bound := context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: pool, tx: tx})
	// Do not touch the session before a possibly blocked statement. Touch holds
	// its row lock until commit and would otherwise delay logout behind the
	// settings wait. The staged document remains invisible until final approval.
	if err := ctx.Err(); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return false, err
	}
	if err := settingswrite.Check(bound); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
