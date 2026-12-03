package httpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/shop"
)

type measuredShopCatalogBackend struct {
	shop.Backend
	state shop.State
	reads int
}

func (b *measuredShopCatalogBackend) Read(context.Context) (shop.State, error) {
	b.reads++
	return b.state, nil
}

func TestShopCatalogUsesOneSnapshotAndShowsJoinableGroups(t *testing.T) {
	s, h, _, _, _, _ := newPersistentAdminTestServer(t)
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	state := shop.InitialState()
	state.Catalog.Enabled = true
	for _, key := range []string{"book", "retired"} {
		state.Catalog.Products = append(state.Catalog.Products, shop.Product{Key: key, Title: key, Mode: "group", Kind: "virtual", Enabled: key == "book", Currency: "CNY", Price: 100, Stock: 3, Group: &shop.GroupPlan{Hours: 1, Price: 90, Size: 2}})
	}
	group := shop.Group{ID: "group-open", Product: "book", Status: "open", Size: 2, Paid: 1, ExpiresAt: stamp.Add(time.Hour), Orders: []string{"private-order-reference"}}
	state.Groups[group.ID] = group
	group.ID, group.Product = "group-unlisted", "retired"
	state.Groups[group.ID] = group
	group.ID, group.Product, group.ExpiresAt = "group-ended", "book", stamp
	state.Groups[group.ID] = group
	state.Coupons = []shop.Coupon{{Code: "BOOK10", Enabled: true, ClaimLimit: 2, StartsAt: stamp.Add(-time.Hour), EndsAt: stamp.Add(time.Hour)}}
	state.Claims["private-claim"] = shop.CouponClaim{Code: "BOOK10", UserID: 4, Status: "available"}
	backend := &measuredShopCatalogBackend{state: state}
	s.SetShopService(&shop.Service{Backend: backend, Now: func() time.Time { return stamp }})
	w := serveContentAPI(h, nil, "GET", "https://example.test/api/v1/shop/catalog", "", nil)
	if w.Code != 200 || backend.reads != 1 {
		t.Fatalf("status %d, shop reads %d", w.Code, backend.reads)
	}
	var response struct {
		Groups  []shop.PublicGroup
		Coupons []shop.CouponOption
		Catalog shop.Catalog
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Groups) != 1 || response.Groups[0].ID != "group-open" || len(response.Catalog.Products) != 1 || len(response.Coupons) != 1 || response.Coupons[0].Remaining != 1 || response.Coupons[0].UserClaimCount != 0 {
		t.Fatalf("unexpected storefront %+v", response)
	}
	for _, private := range []string{"group-unlisted", "group-ended", "private-order-reference", "private-claim"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("unexpected field on storefront: %s", private)
		}
	}
}
