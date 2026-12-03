package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type redemptionTransactionKey struct{}

// The voucher and its ledger update share one transaction. Give each existing
// ledger its own savepoint so a rejected reward rolls back its tentative writes
// while the outer transaction can release the voucher reservation.
func beginRedemptionLedger(ctx context.Context, pool *pgxpool.Pool, options pgx.TxOptions) (pgx.Tx, error) {
	if bound, ok := ctx.Value(redemptionTransactionKey{}).(authorizationTransaction); ok && bound.pool == pool {
		return bound.tx.Begin(ctx)
	}
	return pool.BeginTx(ctx, options)
}
