package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
)

func checkUserWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) error {
	bound := context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: pool, tx: tx})
	return auth.CheckWriteAuthorization(bound)
}

func commitUserWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) error {
	if err := checkUserWrite(ctx, pool, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
