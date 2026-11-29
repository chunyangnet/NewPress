package httpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"newpress.local/newpress/internal/shop"
)

func TestShopProductValidationHTTPDetails(t *testing.T) {
	s, h, _, _, cookie, admin := newPersistentAdminTestServer(t)
	backend, err := shop.NewFileBackend("")
	if err != nil {
		t.Fatal(err)
	}
	s.SetShopService(&shop.Service{Backend: backend})
	for _, tc := range []struct {
		field, message, code string
		product              shop.Product
	}{
		{"group.price", "拼团价必须大于 0 且低于商品售价", "shop.invalid", shop.Product{Key: "group", Title: "拼团商品", Kind: "physical", Mode: "group", Currency: "CNY", Price: 1000, Stock: -1, Group: &shop.GroupPlan{Price: 1000, Size: 2, Hours: 24}}},
		{"services.link", "跳转地址", "shop.service_modules_invalid", shop.Product{Key: "service", Title: "服务商品", Kind: "virtual", Mode: "direct", Currency: "CNY", Price: 1000, Stock: -1, Services: &shop.ServiceModules{Mode: "custom", Items: []shop.ServiceModule{{Title: "售后", Icon: "wallet", Link: "javascript:alert(1)"}}}}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			catalog := shop.InitialState().Catalog
			catalog.Products = []shop.Product{tc.product}
			body, err := json.Marshal(catalog)
			if err != nil {
				t.Fatal(err)
			}
			response := serveContentAPI(h, cookie, "PUT", "https://example.test/api/v1/admin/shop", string(body), authenticatedAPIHeaders(admin))
			var result struct {
				Error struct {
					Code, Message string
					Details       shop.ProductValidationError
				}
			}
			if response.Code != 422 || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Error.Code != tc.code || result.Error.Details.Product != tc.product.Key || result.Error.Details.Field != tc.field || !strings.Contains(result.Error.Message, tc.message) {
				t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
			}
			stored, err := backend.Read(t.Context())
			if err != nil || len(stored.Catalog.Products) != 0 {
				t.Fatalf("invalid product was saved: %v", err)
			}
		})
	}
}
