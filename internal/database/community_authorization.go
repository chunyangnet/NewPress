package database

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/community"
)

func communityWriteContext(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, authorizationTransactionKey{}, authorizationTransaction{pool: pool, tx: tx})
}

func commitCommunityWrite(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx, current *community.Circle, slug string, actor community.Actor, cmd community.Command, now time.Time, prepared community.Result) error {
	if err := community.RecheckWriteActor(communityWriteContext(ctx, pool, tx), current, slug, actor, cmd, now, prepared); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
