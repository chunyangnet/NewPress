package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/virtualcurrency"
)

type authorizationTransactionKey struct{}
type authorizationTransaction struct {
	pool *pgxpool.Pool
	tx   pgx.Tx
}

type authorizationQuery interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Authorization reads/touches use this private binding. Reusing the pending
// user or currency transaction avoids a second pool acquisition while its
// connection is held, including MaxConns=1. A different pool stays independent.
func authorizationQueries(ctx context.Context, pool *pgxpool.Pool) authorizationQuery {
	if selected, ok := ctx.Value(authorizationTransactionKey{}).(authorizationTransaction); ok && selected.pool == pool && selected.tx != nil {
		return selected.tx
	}
	return pool
}

func checkCurrencyWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) error {
	bound := context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: pool, tx: tx})
	return virtualcurrency.CheckWriteAuthorization(bound)
}

func commitCurrencyWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) error {
	if err := checkCurrencyWrite(ctx, pool, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
