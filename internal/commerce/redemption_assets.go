package commerce

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"sort"
	"time"

	"newpress.local/newpress/internal/progression"
	"newpress.local/newpress/internal/recognition"
	"newpress.local/newpress/internal/shop"
	"newpress.local/newpress/internal/virtualcurrency"
)

var couponKey = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{2,39}$`)

func (a RedemptionAsset) valid() bool {
	if !recognition.TextOK(a.Name, 1, 80) || a.Amount <= 0 || a.Precision < 0 || a.Precision > 6 || a.Kind != "currency" && a.Precision != 0 {
		return false
	}
	switch a.Kind {
	case "currency":
		return virtualcurrency.ValidCurrencyKey(a.Key)
	case "experience":
		return a.Key == ""
	case "membership":
		return virtualcurrency.ValidCurrencyKey(a.Key) && a.Amount <= progression.MaxMembershipDays
	case "title", "medal":
		return virtualcurrency.ValidCurrencyKey(a.Key) && a.Amount == 1
	case "coupon":
		return couponKey.MatchString(a.Key) && a.Amount == 1
	}
	return false
}

type RedemptionOption struct {
	Kind      string `json:"kind"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Precision int    `json:"precision"`
	Maximum   string `json:"maximum"`
}

func (s *Service) RedemptionOptions(ctx context.Context) ([]RedemptionOption, error) {
	out := []RedemptionOption{}
	if s.Currencies != nil {
		coins, err := s.Currencies.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, c := range coins {
			cfg := c.Settings
			if cfg.Enabled {
				out = append(out, RedemptionOption{"currency", c.Key, cfg.Name, cfg.Precision, virtualcurrency.FormatAmount(cfg.MaxBalance, cfg.Precision)})
			}
		}
	}
	if s.Members != nil {
		cfg, err := s.Members.Settings(ctx)
		if err != nil {
			return nil, err
		}
		if cfg.Experience.Enabled {
			out = append(out, RedemptionOption{"experience", "", cfg.Experience.Name, 0, stringID(cfg.Experience.Maximum)})
		}
		if cfg.Membership.Enabled {
			for _, p := range cfg.Membership.Plans {
				if p.Enabled {
					out = append(out, RedemptionOption{"membership", p.Key, p.Name, 0, stringID(progression.MaxMembershipDays)})
				}
			}
		}
	}
	if s.Recognition != nil {
		st, err := s.Recognition.Backend.Read(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range st.Settings.Badges {
			if b.Enabled && (b.Kind == "title" || b.Kind == "medal") {
				out = append(out, RedemptionOption{b.Kind, b.Key, b.Name, 0, "1"})
			}
		}
	}
	if s.Shop != nil {
		st, err := s.Shop.Backend.Read(ctx)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		if st.Catalog.Enabled {
			for _, c := range st.Coupons {
				if c.Enabled && !now.Before(c.StartsAt) && now.Before(c.EndsAt) {
					out = append(out, RedemptionOption{"coupon", c.Code, c.Title, 0, "1"})
				}
			}
		}
	}
	return out, nil
}
func (s *Service) resolveRedemptionAsset(ctx context.Context, in IssueCodesInput) (RedemptionAsset, error) {
	options, err := s.RedemptionOptions(ctx)
	if err != nil {
		return RedemptionAsset{}, err
	}
	for _, o := range options {
		if o.Kind != in.Kind || o.Key != in.Key {
			continue
		}
		n, err := virtualcurrency.ParseAmount(in.Amount, o.Precision)
		maximum, _ := virtualcurrency.ParseAmount(o.Maximum, o.Precision)
		a := RedemptionAsset{Kind: o.Kind, Key: o.Key, Name: o.Name, Precision: o.Precision, Amount: n}
		if err != nil || n > maximum || !a.valid() {
			return RedemptionAsset{}, ErrInvalid
		}
		return a, nil
	}
	return RedemptionAsset{}, ErrCodeAsset
}

func (s *Service) grantRedemption(ctx context.Context, c RedemptionCode, r RedemptionClaim) error {
	a := c.Asset
	reason := "兑换码 · " + c.Title + " · " + c.Hint
	switch a.Kind {
	case "currency":
		if s.Currencies == nil {
			return ErrUnavailable
		}
		store, err := s.Currencies.Store(ctx, a.Key)
		if err != nil {
			return err
		}
		cfg, err := store.Settings(ctx)
		if err != nil {
			return err
		}
		if cfg.Precision != a.Precision {
			return ErrCodeAsset
		}
		_, err = store.Credit(ctx, virtualcurrency.CreditInput{UserID: r.UserID, Amount: a.Amount, ExpectedVersion: cfg.Version, Source: reason, RequestID: r.Request})
		return err
	case "experience":
		if s.Members == nil {
			return ErrUnavailable
		}
		cfg, err := s.Members.Settings(ctx)
		if err != nil {
			return err
		}
		_, err = s.Members.RedeemExperience(ctx, progression.Adjustment{ActorID: c.Issuer, UserID: r.UserID, Delta: a.Amount, ExpectedVersion: cfg.Version, RequestID: r.Request, Reason: reason})
		return err
	case "membership":
		if s.Members == nil {
			return ErrUnavailable
		}
		_, err := s.Members.RedeemMembership(ctx, r.UserID, a.Key, int(a.Amount), r.Request, reason)
		return err
	case "title", "medal":
		if s.Recognition == nil {
			return ErrUnavailable
		}
		return s.Recognition.RedeemBadge(ctx, r.Request, recognition.BadgeReceipt{ActorID: c.Issuer, UserID: r.UserID, Kind: a.Kind, Key: a.Key})
	case "coupon":
		if s.Shop == nil {
			return ErrUnavailable
		}
		_, err := s.Shop.ClaimRedemptionCoupon(ctx, r.UserID, a.Key, r.Request)
		return err
	}
	return ErrInvalid
}

// Only definitive business rejections release capacity. Storage failures retain
// the same request until the target ledger confirms the outcome.
func redemptionDenied(err error) bool {
	for _, denied := range []error{ErrCodeAsset, virtualcurrency.ErrBalanceLimit, virtualcurrency.ErrDisabled, virtualcurrency.ErrCurrencyNotFound, progression.ErrDisabled, progression.ErrMemberConflict, progression.ErrPending, progression.ErrLimit, recognition.ErrConflict, recognition.ErrDisabled, shop.ErrNotFound, shop.ErrDisabled, shop.ErrStock, shop.ErrIneligible} {
		if errors.Is(err, denied) {
			return true
		}
	}
	return false
}

type RedemptionCodeView struct {
	RedemptionCode
	Reward string `json:"reward"`
	Status string `json:"status"`
}

func (s *Service) RedemptionOverview(ctx context.Context) ([]RedemptionCodeView, []RedemptionRecord, error) {
	st, err := s.Backend.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	codes := make([]RedemptionCodeView, 0, len(st.Codes))
	now := time.Now().UTC()
	for _, c := range st.Codes {
		codes = append(codes, RedemptionCodeView{c, c.Asset.Label(), c.Status(now)})
	}
	sort.Slice(codes, func(i, j int) bool {
		if codes[i].Created.Equal(codes[j].Created) {
			return codes[i].ID < codes[j].ID
		}
		return codes[i].Created.After(codes[j].Created)
	})
	return codes, redemptionRecords(st, 0), nil
}

func (s *Service) recoverRedemptions(ctx context.Context, st State) error {
	var pending []RedemptionClaim
	for _, r := range st.Claims {
		if r.Completed.IsZero() {
			pending = append(pending, r)
		}
	}
	slices.SortFunc(pending, func(a, b RedemptionClaim) int { return a.Created.Compare(b.Created) })
	for _, r := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, _, _ = s.finishRedemption(ctx, claimKey(r.CodeID, r.UserID), r.Request)
	}
	return ctx.Err()
}
