package shop

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// ProductValidationError retains the domain error while identifying the exact
// editable field. Index is zero-based for repeated rows, and -1 otherwise.
type ProductValidationError struct {
	Product string `json:"product"`
	Field   string `json:"field"`
	Index   int    `json:"index"`
	Message string `json:"-"`
}

func (e *ProductValidationError) Error() string { return e.Message }
func (e *ProductValidationError) Unwrap() error {
	if e.Field == "services" || strings.HasPrefix(e.Field, "services.") {
		return ErrServiceModules
	}
	return ErrInvalid
}

func productInvalid(p Product, field string, index int, message string) error {
	title := p.Title
	if strings.TrimSpace(title) == "" {
		title = p.Key
	}
	return &ProductValidationError{Product: p.Key, Field: field, Index: index, Message: fmt.Sprintf("商品「%s」：%s", title, message)}
}

func validateProductFields(p Product) error {
	checks := []struct {
		invalid bool
		field   string
		message string
	}{
		{!keyPattern.MatchString(p.Key), "key", "商品编号须以小写字母或数字开头，只能包含小写字母、数字、连字符和下划线，最多 64 字符。"},
		{!nameOK(p.Title, 80), "title", "商品名称须填写 1 至 80 字，不能包含 <、> 或换行。"},
		{!textOK(p.Summary, 4000), "summary", "商品介绍最多 4000 字，不能包含 <、> 或空字符；富文本请填写在详细介绍中。"},
		{!textOK(p.Category, 80), "category", "分类最多 80 字，不能包含 <、> 或空字符。"},
		{!imageOK(p.Image), "image", "商品封面地址须使用以 / 开头的站内路径或 HTTPS 地址，最多 2000 字节，不能包含账号密码、反斜杠或换行。"},
		{!member(p.Kind, "virtual", "physical", "cdk", "donation", "raffle", "bundle"), "kind", "请选择有效的交付类型。"},
		{!member(p.Mode, "direct", "presale", "deposit", "installment", "group"), "mode", "请选择有效的购买方案。"},
		{!currencyOK(p.Currency) || p.Precision < 0 || p.Precision > 6 || p.Currency == "CNY" && p.Precision != 0 && p.Precision != 2, "currency", "计价货币或金额精度无效，请重新选择计价货币。"},
		{p.Price < 1 || !priceOK(p.Price), "price", "售价必须大于 0，且不能超过所选货币的金额上限。"},
		{!priceOK(p.CompareAt), "compare_at", "划线参考价须为非负金额，且不能超过所选货币的金额上限；不显示时填 0。"},
		{!priceOK(p.ShippingFee), "shipping_fee", "每单运费须为非负金额，且不能超过所选货币的金额上限；免运费时填 0。"},
		{p.Stock < -1 || p.Stock > 1_000_000_000, "stock", "库存须为 -1 至 1000000000 的整数，-1 表示不限量。"},
		{len(p.Variants) > 100, "variants", "商品规格最多 100 个，请移除多余规格。"},
		{len(p.Codes) > 10000, "codes", "可用卡密最多 10000 条，请移除多余卡密。"},
		{len(p.Bundle) > 50, "bundle", "捆绑包最多包含 50 个商品，请移除多余商品。"},
		{!textOK(p.Delivery, 16000), "delivery", "付款后显示的内容最多 16000 字，不能包含 <、> 或空字符。"},
		{p.Kind != "cdk" && len(p.Codes) > 0, "kind", "只有 CDK 卡密商品可以配置可用卡密，请确认交付类型。"},
		{p.Kind != "bundle" && len(p.Bundle) > 0, "kind", "只有捆绑包可以包含组合商品，请确认交付类型。"},
		{!imagesOK(p.Images, p.Image), "images", "商品图组含封面最多 12 张，每张须为有效的站内路径或 HTTPS 图片地址（最多 2000 字节）。"},
		{!imagesOK(p.DetailImages, ""), "detail_images", "详情长图最多 12 张，每张须为有效的站内路径或 HTTPS 图片地址（最多 2000 字节）。"},
		{!textOK(p.Description, 16000), "description_source", "商品详细介绍的纯文本最多 16000 字，不能包含 <、> 或空字符。"},
		{len(p.DescriptionSource) > MaxDescriptionBytes || !utf8.ValidString(p.DescriptionSource) || strings.ContainsRune(p.DescriptionSource, '\x00') || p.DescriptionAuthorID < 0, "description_source", "商品详细介绍须为有效文本，不能包含空字符，且不能超过 256 KiB，请缩短后保存。"},
		{len(p.Variants) > 0 && member(p.Kind, "donation", "raffle", "bundle"), "kind", "捐赠、抽奖码和捆绑包不支持商品规格，请移除规格或调整交付类型。"},
	}
	for _, check := range checks {
		if check.invalid {
			return productInvalid(p, check.field, -1, check.message)
		}
	}
	return validateProductServices(p)
}

func validateProductServices(p Product) error {
	c := p.Services
	if c == nil {
		return nil
	}
	if !member(c.Mode, "auto", "custom", "hidden") || len(c.Items) > MaxServiceModules {
		return productInvalid(p, "services", -1, "服务说明显示方式无效或超过 60 项，请调整服务说明。")
	}
	seen := map[string]bool{}
	for i, item := range c.Items {
		field, reason := "", ""
		switch {
		case !nameOK(item.Title, 24):
			field, reason = "title", "标题须填写 1 至 24 字，不能包含 <、> 或换行。"
		case !textOK(item.Description, 100):
			field, reason = "description", "说明最多 100 字，不能包含 <、> 或空字符。"
		case !serviceLinkOK(item.Link):
			field, reason = "link", "跳转地址须使用站内路径或 HTTPS 地址，最多 2000 字节，不能包含账号密码或空白字符。"
		case !slices.ContainsFunc(serviceLibrary.Icons, func(icon ServiceIcon) bool { return icon.Key == item.Icon }):
			field, reason = "icon", "图标无效，请重新选择图标。"
		case item.Template != "" && (seen[item.Template] || !slices.ContainsFunc(serviceLibrary.Templates, func(t ServiceTemplate) bool { return t.Template == item.Template })):
			field, reason = "template", "模板不存在或重复，请移除此项后重新选择。"
		}
		if field != "" {
			return productInvalid(p, "services."+field, i, fmt.Sprintf("服务说明第 %d 项：%s", i+1, reason))
		}
		seen[item.Template] = true
	}
	return nil
}

func validateProductVariants(p Product) error {
	seen := map[string]bool{}
	for i, v := range p.Variants {
		field, reason := "", ""
		switch {
		case !keyPattern.MatchString(v.Key):
			field, reason = "key", "规格编号须以小写字母或数字开头，只能包含小写字母、数字、连字符和下划线，最多 64 字符。"
		case seen[v.Key]:
			field, reason = "key", "规格编号与前面的规格重复，请使用不同编号。"
		case !nameOK(v.Title, 80):
			field, reason = "title", "规格名称须填写 1 至 80 字，不能包含 <、> 或换行。"
		case !imageOK(v.Image):
			field, reason = "image", "规格图片须使用站内路径或 HTTPS 地址，最多 2000 字节。"
		case v.Price < 1 || !priceOK(v.Price):
			field, reason = "price", "规格售价必须大于 0，且不能超过所选货币的金额上限。"
		case v.Stock < -1 || v.Stock > 1_000_000_000:
			field, reason = "stock", "规格库存须为 -1 至 1000000000 的整数，-1 表示不限量。"
		}
		if field != "" {
			return productInvalid(p, "variants."+field, i, fmt.Sprintf("第 %d 个规格：%s", i+1, reason))
		}
		seen[v.Key] = true
	}
	return nil
}

func validateProductPlan(p Product) error {
	invalid := func(field, message string) error { return productInvalid(p, field, -1, message) }
	if p.Kind == "donation" {
		if p.Mode != "direct" {
			return invalid("mode", "捐赠商品只支持直接购买。")
		}
		if p.MaxDonation < p.Price || !priceOK(p.MaxDonation) {
			return invalid("max_donation", "单笔捐赠金额上限不能低于商品售价，且不能超过所选货币的金额上限。")
		}
	}
	if member(p.Mode, "presale", "deposit") && p.ReleaseAt.IsZero() {
		return invalid("release_at", "请填写有效的预计交付时间。")
	}
	switch p.Mode {
	case "deposit":
		if !p.BalanceDueAt.After(p.ReleaseAt) {
			return invalid("balance_due_at", "尾款到期时间必须晚于预计交付时间，请调整两个时间的先后顺序。")
		}
		if p.Deposit < 1 || p.Deposit >= p.Price {
			return invalid("deposit", "每件商品定金必须大于 0 且低于商品售价。")
		}
		if len(p.Variants) > 0 {
			return invalid("variants", "定金 / 尾款方案不支持商品规格，请移除规格或调整购买方案。")
		}
	case "installment":
		v := p.Installment
		if v == nil || len(v.Periods) == 0 || len(v.Periods) > 12 {
			return invalid("installment.periods", "可选分期期数须填写 1 至 12 组，用逗号分隔，例如 3, 6, 12。")
		}
		if v.IntervalDays < 1 || v.IntervalDays > 366 {
			return invalid("installment.interval_days", "每期间隔须为 1 至 366 天。")
		}
		if v.InterestBPS < 0 || v.InterestBPS > 10000 {
			return invalid("installment.interest_bps", "每期平息费率须在 0% 至 100% 之间，0 表示免息。")
		}
		seen := map[int]bool{}
		for _, n := range v.Periods {
			if n < 2 || n > 36 || seen[n] {
				return invalid("installment.periods", "可选期数须为 2 至 36 之间的不重复整数，用逗号分隔。")
			}
			seen[n] = true
		}
	case "group":
		v := p.Group
		if v == nil || v.Size < 2 || v.Size > 100 {
			return invalid("group.size", "成团人数须为 2 至 100 人。")
		}
		if v.Price < 1 || v.Price >= p.Price {
			return invalid("group.price", "拼团价必须大于 0 且低于商品售价。")
		}
		if v.Hours < 1 || v.Hours > 720 {
			return invalid("group.hours", "成团时限须为 1 至 720 小时。")
		}
		if len(p.Variants) > 0 {
			return invalid("variants", "拼团方案不支持商品规格，请移除规格或调整购买方案。")
		}
	}
	return nil
}

func validateProductRaffle(p Product, campaigns map[string]bool) error {
	invalid := func(field, message string) error { return productInvalid(p, "raffle."+field, -1, message) }
	r := p.Raffle
	if p.Mode != "direct" {
		return productInvalid(p, "mode", -1, "抽奖码只支持直接购买。")
	}
	if r == nil || !member(r.Mode, "instant", "scheduled") {
		return invalid("mode", "请选择有效的开奖方式。")
	}
	if !nameOK(r.Prize, 1000) {
		return invalid("prize", "奖品说明须填写 1 至 1000 字，不能包含 <、> 或换行。")
	}
	if r.Mode == "scheduled" && r.DrawAt.IsZero() {
		return invalid("draw_at", "请填写有效的统一开奖时间。")
	}
	if len(r.Tiers) > 12 {
		return invalid("tiers", "奖池明细最多 12 个奖项，请移除多余奖项。")
	}
	if r.Campaign != "" && (!keyPattern.MatchString(r.Campaign) || !campaigns[r.Campaign]) {
		return invalid("campaign", "所属抽奖活动不存在，请重新选择活动或选择独立商品。")
	}
	for _, cap := range []struct {
		field, label string
		value, limit int
	}{{"ticket_limit", "本商品券码总量", r.TicketLimit, 1_000_000_000}, {"user_limit", "本商品每人限购", r.UserLimit, 1_000_000_000}, {"order_limit", "每单限购", r.OrderLimit, 99}} {
		if cap.value < 0 || cap.value > cap.limit {
			return invalid(cap.field, fmt.Sprintf("%s须为 0 至 %d 的整数，0 表示不限量。", cap.label, cap.limit))
		}
	}
	seen, total := map[string]bool{}, 0
	for i, tier := range r.Tiers {
		field, reason := "", ""
		switch {
		case !nameOK(tier.Prize, 120) || strings.TrimSpace(tier.Prize) != tier.Prize:
			field, reason = "prize", "奖项名称须填写 1 至 120 字，不能包含首尾空格、<、> 或换行。"
		case seen[tier.Prize]:
			field, reason = "prize", "奖项名称与前面的奖项重复，请填写不同名称。"
		case r.Mode == "instant" && (tier.WinBPS < 1 || tier.WinBPS > 10000 || tier.Winners != 0):
			field, reason = "win_bps", "即时开奖的中奖概率须为 0.01% 至 100%，不填写中奖名额。"
		case r.Mode == "scheduled" && (tier.Winners < 1 || tier.Winners > 1000 || tier.WinBPS != 0):
			field, reason = "winners", "定时开奖的中奖名额须为 1 至 1000 的整数，不填写中奖概率。"
		}
		if field != "" {
			return productInvalid(p, "raffle.tiers."+field, i, fmt.Sprintf("第 %d 个奖项：%s", i+1, reason))
		}
		seen[tier.Prize] = true
		if r.Mode == "instant" {
			total += tier.WinBPS
		} else {
			total += tier.Winners
		}
	}
	if len(r.Tiers) > 0 && (r.Mode == "instant" && (total != r.WinBPS || total > 10000) || r.Mode == "scheduled" && (total != r.Winners || total > 1000)) {
		field, reason := "win_bps", "奖项中奖概率合计须与总中奖概率一致，且不能超过 100%。"
		if r.Mode == "scheduled" {
			field, reason = "winners", "奖项中奖名额合计须与总名额一致，且不能超过 1000 个。"
		}
		return productInvalid(p, "raffle.tiers."+field, len(r.Tiers)-1, reason)
	}
	if r.WinBPS < 0 || r.WinBPS > 10000 {
		return invalid("win_bps", "中奖概率须在 0% 至 100% 之间。")
	}
	if r.Winners < 1 || r.Winners > 1000 {
		return invalid("winners", "中奖名额须为 1 至 1000 的整数。")
	}
	return nil
}
