package articlewidgets

import (
	"context"

	"newpress.local/newpress/internal/virtualcurrency"
)

func claimRequestID(ctx context.Context, post, author int64, c Config, actor string) string {
	return "npw_" + digest(scopedKey(ctx, post, author, c)+":"+actor)
}

// confirmedClaimReceipt never calls Transfer. A missing or inconsistent
// receipt must not turn a paused recovery request into a new debit.
func confirmedClaimReceipt(ctx context.Context, ledger virtualcurrency.Store, in virtualcurrency.TransferInput, expectedRequestID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if in.RequestID != expectedRequestID {
		return false, virtualcurrency.ErrStoreUnavailable
	}
	entries, fingerprint, err := ledger.Receipt(ctx, in.UserID, in.RequestID)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if len(entries) == 0 && fingerprint == "" {
		return false, nil
	}
	if len(entries) != 2 || fingerprint != virtualcurrency.TransferFingerprint(in.RecipientID, in.Amount) {
		return false, virtualcurrency.ErrStoreUnavailable
	}
	sent, received := entries[0], entries[1]
	if sent.Kind == "transfer_in" && received.Kind == "transfer_out" {
		sent, received = received, sent
	}
	if sent.ID < 1 || received.ID < 1 || sent.ID == received.ID || sent.OperationID < 1 || sent.OperationID != received.OperationID ||
		sent.Kind != "transfer_out" || received.Kind != "transfer_in" || sent.ActorID != in.UserID || received.ActorID != in.UserID ||
		sent.UserID != in.UserID || received.UserID != in.RecipientID || sent.PeerID != in.RecipientID || received.PeerID != in.UserID ||
		sent.Delta != -in.Amount || received.Delta != in.Amount || sent.Balance < 0 || received.Balance < 0 {
		return false, virtualcurrency.ErrStoreUnavailable
	}
	return true, nil
}
