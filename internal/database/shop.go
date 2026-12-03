package database

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/shop"
)

type ShopBackend struct{ pool *pgxpool.Pool }

func NewShopBackend(pool *pgxpool.Pool) *ShopBackend { return &ShopBackend{pool: pool} }
func (b *ShopBackend) Read(ctx context.Context) (shop.State, error) {
	var raw []byte
	err := b.pool.QueryRow(ctx, `SELECT data FROM np_shop_state WHERE id=1`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return shop.InitialState(), nil
	}
	if err != nil {
		return shop.State{}, err
	}
	var state shop.State
	if err = json.Unmarshal(raw, &state); err == nil {
		shop.NormalizeState(&state)
		err = shop.ValidateState(state)
	}
	return state, err
}

type shopCheckoutKey struct{}

func shopCheckoutTransaction(ctx context.Context, pool *pgxpool.Pool) pgx.Tx {
	bound, ok := ctx.Value(shopCheckoutKey{}).(authorizationTransaction)
	if ok && bound.pool == pool {
		return bound.tx
	}
	return nil
}

func (b *ShopBackend) Update(ctx context.Context, fn func(*shop.State) error) error {
	return b.update(ctx, func(_ pgx.Tx, s *shop.State) error { return fn(s) })
}

// UpdateCheckout allows account and progression reads on the same pool to
// use the pending shop transaction after it has acquired the inventory lock.
func (b *ShopBackend) UpdateCheckout(ctx context.Context, fn func(context.Context, *shop.State) error) error {
	return b.update(ctx, func(tx pgx.Tx, s *shop.State) error {
		bound := context.WithValue(ctx, shopCheckoutKey{}, authorizationTransaction{pool: b.pool, tx: tx})
		return fn(bound, s)
	})
}

func (b *ShopBackend) update(ctx context.Context, fn func(pgx.Tx, *shop.State) error) error {
	tx, err := beginRedemptionLedger(ctx, b.pool, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	initial, _ := json.Marshal(shop.InitialState())
	if _, err = tx.Exec(ctx, `INSERT INTO np_shop_state(id,data) VALUES(1,$1) ON CONFLICT(id) DO NOTHING`, initial); err != nil {
		return err
	}
	var raw []byte
	if err = tx.QueryRow(ctx, `SELECT data FROM np_shop_state WHERE id=1 FOR UPDATE`).Scan(&raw); err != nil {
		return err
	}
	var state shop.State
	if err = json.Unmarshal(raw, &state); err != nil {
		return err
	}
	shop.NormalizeState(&state)
	if err = shop.ValidateState(state); err != nil {
		return err
	}
	if err = fn(tx, &state); err != nil {
		return err
	}
	if err = shop.ValidateState(state); err != nil {
		return err
	}
	raw, err = json.Marshal(state)
	if err != nil {
		return err
	}
	if len(raw) > shop.MaxStateBytes {
		return shop.ErrUnavailable
	}
	// Replayed receipts and idle worker ticks often leave the aggregate identical.
	// Comparing JSONB avoids generating a new row version for these transactions.
	if _, err = tx.Exec(ctx, `UPDATE np_shop_state SET data=$1 WHERE id=1 AND data IS DISTINCT FROM $1::jsonb`, raw); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
