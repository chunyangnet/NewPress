package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/comment"
)

func checkCommentWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) error {
	bound := context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: pool, tx: tx})
	return comment.CheckWriteAuthorization(bound)
}

func commitCommentWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) error {
	if err := checkCommentWrite(ctx, pool, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
