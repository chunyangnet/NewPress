package commerce

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/recognition"
	"newpress.local/newpress/internal/shop"
	"newpress.local/newpress/internal/virtualcurrency"
)

func redemptionInput(kind, key, amount string) IssueCodesInput {
	return IssueCodesInput{Kind: kind, Key: key, Amount: amount, Title: "读者礼", Count: 1, Limit: 1, ValidDays: 3, RequestID: NewID()}
}
func issueForTest(t *testing.T, s *Service, in IssueCodesInput) string {
	t.Helper()
	codes, err := s.IssueCodes(t.Context(), 2, in)
	if err != nil {
		t.Fatal(err)
	}
	return codes[0]
}
func TestRedemptionAssetsReachTheirLedgers(t *testing.T) {
	f := newCommerceFixture(t)
	s := f.service
	ctx := t.Context()
	cfg, err := s.Members.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Experience.Enabled = true
	if _, err = s.Members.UpdateSettings(ctx, cfg.Version, cfg); err != nil {
		t.Fatal(err)
	}
	badges, err := recognition.NewFileBackend(filepath.Join(f.dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.Recognition = &recognition.Service{Backend: badges, Users: s.Users}
	coupons, err := shop.NewFileBackend(filepath.Join(f.dir, "shop.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.Shop = &shop.Service{Backend: coupons, Users: s.Users}
	now := time.Now()
	if err = coupons.Update(ctx, func(st *shop.State) error {
		st.Catalog.Enabled = true
		st.Coupons = []shop.Coupon{{Code: "BOOK", Title: "书券", Kind: "fixed", Value: 10, Currency: "CNY", PerUserLimit: 1, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), Enabled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []IssueCodesInput{redemptionInput("currency", "main", "3.15"), redemptionInput("currency", "bonus", "2"), redemptionInput("experience", "", "15"), redemptionInput("membership", "member", "7"), redemptionInput("membership", "member", "3"), redemptionInput("medal", "original", "1"), redemptionInput("title", "contributor", "1"), redemptionInput("coupon", "BOOK", "1")} {
		raw := issueForTest(t, s, in)
		r, replay, err := s.RedeemCode(ctx, 3, strings.ToLower(strings.ReplaceAll(raw, "-", " ")))
		if err != nil || replay || r.Pending || r.Kind != in.Kind {
			t.Fatalf("%s %#v %v", in.Kind, r, err)
		}
		second, replay, err := s.RedeemCode(ctx, 3, raw)
		if err != nil || !replay || second != r {
			t.Fatalf("replay %s: %#v %v", in.Kind, second, err)
		}
		second, replay, err = s.RetryRedemption(ctx, 3, r.ID)
		if err != nil || !replay || second != r {
			t.Fatalf("receipt replay %s: %#v %v", in.Kind, second, err)
		}
	}
	for key, want := range map[string]int64{"main": 315, "bonus": 2} {
		store, err := s.Currencies.Store(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := store.Balance(ctx, 3)
		if err != nil || got != want {
			t.Fatalf("%s: %d %v", key, got, err)
		}
	}
	snap, err := s.Members.Snapshot(ctx, 3, 0)
	if err != nil || snap.Account.Experience != 15 || snap.Account.Membership.Until.Sub(snap.Account.Membership.Since) != 10*24*time.Hour {
		t.Fatalf("progression: %+v %v", snap.Account, err)
	}
	identity, err := badges.Read(ctx)
	if err != nil || len(identity.Identity(3).Grants) != 2 || len(identity.Redemptions) != 2 {
		t.Fatalf("badges %+v %v", identity.Identity(3), err)
	}
	state, err := coupons.Read(ctx)
	if err != nil || len(state.Claims) != 1 {
		t.Fatalf("coupon claims %v %v", state.Claims, err)
	}
	if _, err = s.IssueCodes(ctx, 2, redemptionInput("verified", "creator", "1")); !errors.Is(err, ErrCodeAsset) {
		t.Fatalf("verification asset: %v", err)
	}
	raw := issueForTest(t, s, redemptionInput("medal", "original", "1"))
	if _, _, err = s.RedeemCode(ctx, 3, raw); !errors.Is(err, recognition.ErrConflict) {
		t.Fatalf("already owned: %v", err)
	}
	if _, _, err = s.RedeemCode(ctx, 2, raw); err != nil {
		t.Fatalf("rejected claim consumed capacity: %v", err)
	}
	history, err := s.RedemptionHistory(ctx, 3)
	if err != nil || len(history) != 8 {
		t.Fatalf("history: %d %v", len(history), err)
	}
}
func TestRedemptionConcurrentQuotaExpiryAndPrivacy(t *testing.T) {
	f := newCommerceFixture(t)
	s := f.service
	ctx := t.Context()
	in := redemptionInput("currency", "main", "0.01")
	in.Count = 3
	codes, err := s.IssueCodes(ctx, 2, in)
	if err != nil || len(codes) != 3 {
		t.Fatal(codes, err)
	}
	if _, err = s.IssueCodes(ctx, 2, in); !errors.Is(err, ErrCodeBatch) {
		t.Fatalf("repeat issue: %v", err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, _, err := s.RedeemCode(ctx, int64(2+i%2), codes[0])
			if err != nil && !errors.Is(err, ErrCodeUnavailable) {
				t.Error(err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	st, err := s.Backend.Read(ctx)
	if err != nil || len(st.Claims) != 1 {
		t.Fatal(len(st.Claims), err)
	}
	store, _ := s.Currencies.Store(ctx, "main")
	var sum int64
	for _, id := range []int64{2, 3} {
		bal, err := store.Balance(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		sum += bal
	}
	if sum != 1 {
		t.Fatalf("minted %d", sum)
	}
	encoded, _ := json.Marshal(st)
	for _, raw := range codes {
		if strings.Contains(string(encoded), raw) || strings.Contains(string(encoded), strings.ReplaceAll(raw, "-", "")) {
			t.Fatal("stored bearer code")
		}
	}
	id, _ := lookupCode(codes[1])
	if err = s.DisableCode(ctx, id); err != nil {
		t.Fatal(err)
	}
	id, _ = lookupCode(codes[2])
	if err = s.Backend.Update(ctx, func(st *State) error {
		c := st.Codes[id]
		c.Created = time.Now().UTC().Add(-48 * time.Hour)
		c.Expires = c.Created.Add(time.Hour)
		st.Codes[id] = c
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{codes[1], codes[2], "unissued"} {
		if _, _, err = s.RedeemCode(ctx, 3, raw); !errors.Is(err, ErrCodeUnavailable) {
			t.Fatalf("invalid code: %v", err)
		}
	}
}

type failRedemptionCommit struct {
	Backend
	fail bool
}

func (b *failRedemptionCommit) Update(ctx context.Context, fn func(*State) error) error {
	return b.Backend.Update(ctx, func(st *State) error {
		if err := fn(st); err != nil {
			return err
		}
		if b.fail {
			for _, r := range st.Claims {
				if !r.Completed.IsZero() {
					b.fail = false
					return fmt.Errorf("simulated commerce write failure")
				}
			}
		}
		return nil
	})
}
func TestRedemptionLostAcknowledgementSurvivesRestart(t *testing.T) {
	f := newCommerceFixture(t)
	s := f.service
	ctx := t.Context()
	raw := issueForTest(t, s, redemptionInput("currency", "main", "0.15"))
	s.Backend = &failRedemptionCommit{s.Backend, true}
	if _, _, err := s.RedeemCode(ctx, 3, raw); err == nil {
		t.Fatal("expected interrupted completion")
	}
	st, err := s.Backend.Read(ctx)
	if err != nil || len(st.Claims) != 1 {
		t.Fatal(err)
	}
	for _, r := range st.Claims {
		if !r.Completed.IsZero() {
			t.Fatal("expected pending")
		}
	}
	if _, _, err = s.RedeemCode(ctx, 2, raw); !errors.Is(err, ErrCodeUnavailable) {
		t.Fatalf("reservation was lost: %v", err)
	}
	s.Backend, err = NewFileBackend(filepath.Join(f.dir, "commerce.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.Currencies, err = virtualcurrency.NewFileCatalog(filepath.Join(f.dir, "currencies"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, replay, err := s.RedeemCode(ctx, 3, raw); err != nil || !replay {
		t.Fatal(replay, err)
	}
	coin, err := s.Currencies.Store(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	bal, err := coin.Balance(ctx, 3)
	if err != nil || bal != 15 {
		t.Fatal(bal, err)
	}
}

func TestRedemptionRetryOwnReceiptAfterLostAcknowledgement(t *testing.T) {
	f := newCommerceFixture(t)
	s, ctx := f.service, t.Context()
	raw := issueForTest(t, s, redemptionInput("currency", "main", "0.15"))
	s.Backend = &failRedemptionCommit{s.Backend, true}
	if _, _, err := s.RedeemCode(ctx, 3, raw); err == nil {
		t.Fatal("expected an unconfirmed completion")
	}
	history, err := s.RedemptionHistory(ctx, 3)
	if err != nil || len(history) != 1 || !history[0].Pending || history[0].ID == "" {
		t.Fatal(history, err)
	}
	request := history[0].ID
	preview, err := s.PreviewCode(ctx, 3, raw)
	if err != nil || !preview.Pending || preview.Claimed {
		t.Fatal(preview, err)
	}
	for _, invalid := range []struct {
		user    int64
		request string
	}{{2, request}, {3, "redeem-" + NewID()}, {3, raw}, {3, "../retry"}} {
		if _, _, err = s.RetryRedemption(ctx, invalid.user, invalid.request); !errors.Is(err, ErrCodeUnavailable) {
			t.Fatalf("unexpected retry access: %+v: %v", invalid, err)
		}
	}
	// Closing the code prevents new claims but must still settle its prior claim.
	id, _ := lookupCode(raw)
	if err = s.DisableCode(ctx, id); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			receipt, _, err := s.RetryRedemption(ctx, 3, request)
			if err != nil || receipt.Pending || receipt.ID != request {
				t.Errorf("retry: %+v %v", receipt, err)
			}
		})
	}
	wg.Wait()
	receipt, replay, err := s.RetryRedemption(ctx, 3, request)
	if err != nil || !replay || receipt.Pending {
		t.Fatal(receipt, replay, err)
	}
	coin, err := s.Currencies.Store(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if balance, err := coin.Balance(ctx, 3); err != nil || balance != 15 {
		t.Fatal("retry credited twice", balance, err)
	}
	st, err := s.Backend.Read(ctx)
	if err != nil || len(st.Claims) != 1 || st.Codes[id].Used != 1 {
		t.Fatal("retry changed claim capacity", st.Claims, err)
	}
}
