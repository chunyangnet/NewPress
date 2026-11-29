package shop

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestProductValidationIdentifiesEditableField(t *testing.T) {
	variant := Variant{Key: "personal", Title: "个人版", Price: 100, Stock: -1}
	for _, tc := range []struct {
		name, field, message string
		index                int
		change               func(*Product)
	}{
		{"empty title", "title", "商品名称", -1, func(p *Product) { p.Title = " " }},
		{"unsafe summary", "summary", "详细介绍", -1, func(p *Product) { p.Summary = "<p>介绍</p>" }},
		{"zero price", "price", "大于 0", -1, func(p *Product) { p.Price = 0 }},
		{"cover", "image", "HTTPS", -1, func(p *Product) { p.Image = "http://example.test/a.png" }},
		{"images", "images", "12 张", -1, func(p *Product) { p.Images = make([]string, 13) }},
		{"stock", "stock", "1000000000", -1, func(p *Product) { p.Stock = -2 }},
		{"duplicate variant", "variants.key", "第 2 个规格", 1, func(p *Product) { p.Variants = []Variant{variant, variant} }},
		{"variant price", "variants.price", "规格售价", 0, func(p *Product) { p.Variants = []Variant{variant}; p.Variants[0].Price = 0 }},
		{"duplicate codes", "codes", "第 2 条卡密", 1, func(p *Product) { p.Kind = "cdk"; p.Codes = []string{"PRIVATE-CODE", "PRIVATE-CODE"} }},
		{"donation limit", "max_donation", "不能低于", -1, func(p *Product) { p.Kind = "donation"; p.MaxDonation = 1 }},
		{"group price", "group.price", "低于商品售价", -1, func(p *Product) { p.Mode = "group"; p.Group = &GroupPlan{Size: 2, Price: p.Price, Hours: 24} }},
		{"deposit date", "balance_due_at", "晚于预计交付", -1, func(p *Product) {
			p.Mode = "deposit"
			p.ReleaseAt = time.Now()
			p.BalanceDueAt = p.ReleaseAt
			p.Deposit = 1
		}},
		{"installment periods", "installment.periods", "不重复整数", -1, func(p *Product) {
			p.Mode = "installment"
			p.Installment = &InstallmentPlan{Periods: []int{3, 3}, IntervalDays: 30}
		}},
		{"empty bundle", "bundle", "至少需要", -1, func(p *Product) { p.Kind = "bundle" }},
		{"missing bundle child", "bundle.product", "第 1 个组合商品", 0, func(p *Product) { p.Kind = "bundle"; p.Bundle = []BundleItem{{Product: "missing", Quantity: 1}} }},
		{"description bytes", "description_source", "256 KiB", -1, func(p *Product) { p.DescriptionSource = strings.Repeat("字", 90000) }},
		{"service link", "services.link", "服务说明第 1 项", 0, func(p *Product) {
			p.Services = &ServiceModules{Mode: "custom", Items: []ServiceModule{{Title: "支持", Icon: "wallet", Link: "javascript:alert(1)"}}}
		}},
		{"raffle tier", "raffle.tiers.prize", "第 2 个奖项", 1, func(p *Product) {
			p.Kind = "raffle"
			p.Raffle = &RafflePlan{Mode: "instant", Prize: "奖品", Winners: 1, WinBPS: 200, Tiers: []RaffleTier{{Prize: "一等奖", WinBPS: 100}, {Prize: "一等奖", WinBPS: 100}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Product{Key: "test-product", Title: "测试商品", Kind: "virtual", Mode: "direct", Currency: "CNY", Price: 1000, Stock: -1}
			tc.change(&p)
			c := InitialState().Catalog
			c.Products = []Product{p}
			err := ValidateCatalog(c)
			var field *ProductValidationError
			if !errors.As(err, &field) || field.Product != p.Key || field.Field != tc.field || field.Index != tc.index || !strings.Contains(field.Message, tc.message) {
				t.Fatalf("unexpected field error: %#v (%v)", field, err)
			}
			cause := ErrInvalid
			if strings.HasPrefix(tc.field, "services") {
				cause = ErrServiceModules
			}
			if !errors.Is(err, cause) {
				t.Fatalf("lost domain error: %v", err)
			}
			if strings.Contains(err.Error(), "PRIVATE-CODE") {
				t.Fatal("error disclosed a card code")
			}
		})
	}
}
