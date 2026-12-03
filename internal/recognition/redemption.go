package recognition

import (
	"context"
	"slices"
	"strconv"
	"time"

	"newpress.local/newpress/internal/virtualcurrency"
)

type BadgeReceipt struct {
	UserID  int64  `json:"user_id,string"`
	ActorID int64  `json:"actor_id,string"`
	Kind    string `json:"kind"`
	Key     string `json:"key"`
}

// A permanent receipt is independent of the limited display history. Retrying
// after a later revocation must never issue the badge a second time.
func (s *Service) RedeemBadge(ctx context.Context, request string, receipt BadgeReceipt) error {
	if !virtualcurrency.ValidRequestID(request) || receipt.UserID < 1 || receipt.ActorID < 1 || (receipt.Kind != "medal" && receipt.Kind != "title") || !virtualcurrency.ValidCurrencyKey(receipt.Key) {
		return ErrInvalid
	}
	return s.Backend.Update(ctx, func(st *State) error {
		if prior, ok := st.Redemptions[request]; ok {
			if prior != receipt {
				return ErrInvalid
			}
			return nil
		}
		badge, ok := st.Settings.Badge(receipt.Key)
		if !ok || !badge.Enabled || badge.Kind != receipt.Kind {
			return ErrDisabled
		}
		a := st.Identity(receipt.UserID)
		now := time.Now().UTC()
		for _, g := range a.Grants {
			if g.Key == badge.Key && g.Active(now) && g.ExpiresAt.IsZero() {
				return ErrConflict
			}
		}
		a.Grants = slices.DeleteFunc(a.Grants, func(g Grant) bool {
			previous, _ := st.Settings.Badge(g.Key)
			return g.Key == badge.Key || badge.Kind == "title" && previous.Kind == "title"
		})
		a.Grants = append(a.Grants, Grant{Key: badge.Key, ActorID: receipt.ActorID, GrantedAt: now})
		if badge.Kind == "medal" && len(a.Equipped) < st.Settings.MaxMedals && !slices.Contains(a.Equipped, badge.Key) {
			a.Equipped = append(a.Equipped, badge.Key)
		}
		a.Version++
		a.History = append(a.History, Event{Action: "grant", Key: badge.Key, ActorID: receipt.ActorID, Reason: "兑换码领取", CreatedAt: now})
		if len(a.History) > 100 {
			a.History = a.History[len(a.History)-100:]
		}
		st.Identities[strconv.FormatInt(receipt.UserID, 10)] = a
		if st.Redemptions == nil {
			st.Redemptions = make(map[string]BadgeReceipt)
		}
		st.Redemptions[request] = receipt
		return nil
	})
}
