// Package waf implements the reviewed, optional NewPress application firewall.
package waf

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrConflict = errors.New("配置已被其他页面修改，请重新加载后保存")

type Rule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
	Icon        string `json:"icon"`
}

func Rules() []Rule {
	return []Rule{
		{"sqli", "SQL 注入防护", "识别联合查询、条件注入与数据库延时探测", "high", "database"},
		{"xss", "XSS 脚本防护", "检测脚本标签、危险协议与内联事件载荷", "high", "code-2"},
		{"traversal", "路径穿越防护", "识别多重编码的目录穿越与本地文件读取", "high", "folder-lock"},
		{"command", "命令注入防护", "检测系统命令、Shell 拼接与执行特征", "critical", "terminal"},
		{"sensitive", "敏感文件保护", "阻止探测环境变量、Git 元数据与数据库备份", "high", "file-lock-2"},
		{"scanner", "恶意扫描器识别", "根据已知扫描工具标识识别自动化探测", "medium", "scan-search"},
		{"protocol", "请求边界检查", "限制异常方法、过长 URL 与超限文本请求体", "medium", "shield-check"},
		{"rate", "CC 频率限制", "按可信客户端 IP 限制一分钟内的请求数量", "medium", "gauge"},
	}
}

type AccessEntry struct {
	Network string    `json:"network"`
	Action  string    `json:"action"`
	Note    string    `json:"note"`
	Expires time.Time `json:"expires,omitempty"`
}

type CustomRule struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Target   string `json:"target"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
	Action   string `json:"action"`
	Enabled  bool   `json:"enabled"`
}

type Settings struct {
	Version       uint64          `json:"version"`
	Mode          string          `json:"mode"`
	Rules         map[string]bool `json:"rules"`
	RatePerMinute int             `json:"rate_per_minute"`
	BodyLimitKiB  int             `json:"body_limit_kib"`
	RetentionDays int             `json:"retention_days"`
	Access        []AccessEntry   `json:"access"`
	Custom        []CustomRule    `json:"custom"`
	GeoNetworks   []GeoNetwork    `json:"geo_networks"`
	GeoLookup     GeoSettings     `json:"geo_lookup"`
}

func Defaults() Settings {
	s := Settings{Version: 1, Mode: "block", Rules: map[string]bool{}, RatePerMinute: 240, BodyLimitKiB: 64, RetentionDays: 7, Access: []AccessEntry{}, Custom: []CustomRule{}, GeoNetworks: []GeoNetwork{}, GeoLookup: defaultGeoSettings()}
	for _, r := range Rules() {
		s.Rules[r.ID] = true
	}
	return s
}

func Network(v string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(v); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(v)
	if err != nil || p.Addr().Is4In6() {
		return netip.Prefix{}, errors.New("请输入有效的 IPv4、IPv6 或 CIDR 网段")
	}
	return p.Masked(), nil
}

func Validate(s Settings) error {
	if err := validateGeoSettings(s.GeoLookup); err != nil {
		return err
	}
	if err := validateGeo(s.GeoNetworks); err != nil {
		return err
	}
	if s.Mode != "block" && s.Mode != "observe" {
		return errors.New("防护模式必须为拦截或观察")
	}
	if s.RatePerMinute < 10 || s.RatePerMinute > 10000 {
		return errors.New("每分钟请求上限应为 10–10000")
	}
	if s.BodyLimitKiB < 8 || s.BodyLimitKiB > 1024 {
		return errors.New("文本请求体上限应为 8–1024 KiB")
	}
	if s.RetentionDays < 1 || s.RetentionDays > 7 {
		return errors.New("事件保留时间应为 1–7 天")
	}
	known := map[string]bool{}
	for _, r := range Rules() {
		known[r.ID] = true
	}
	if len(s.Rules) != len(known) {
		return errors.New("防护规则配置不完整")
	}
	for id := range s.Rules {
		if !known[id] {
			return errors.New("存在未知防护规则")
		}
	}
	if len(s.Access) > 128 || len(s.Custom) > 64 {
		return errors.New("最多允许 128 条访问控制和 64 条自定义规则")
	}
	seen := map[string]bool{}
	for _, entry := range s.Access {
		p, err := Network(entry.Network)
		if err != nil {
			return err
		}
		key := p.String()
		if seen[key] {
			return fmt.Errorf("网段 %s 重复，不能同时配置放行与阻止", key)
		}
		seen[key] = true
		if entry.Action != "allow" && entry.Action != "deny" {
			return errors.New("访问控制动作无效")
		}
		if utf8.RuneCountInString(entry.Note) > 120 || strings.ContainsAny(entry.Note, "\r\n\x00") {
			return errors.New("备注最多 120 字且不能包含换行")
		}
	}
	seen = map[string]bool{}
	for _, r := range s.Custom {
		if len(r.ID) < 1 || len(r.ID) > 64 || seen[r.ID] {
			return errors.New("自定义规则 ID 无效或重复")
		}
		for _, c := range r.ID {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return errors.New("自定义规则 ID 只能包含小写字母、数字和连字符")
			}
		}
		seen[r.ID] = true
		if strings.TrimSpace(r.Name) == "" || utf8.RuneCountInString(r.Name) > 60 || len(r.Value) < 1 || len(r.Value) > 512 {
			return errors.New("规则名称最多 60 字，匹配值为 1–512 字节")
		}
		if r.Target != "path" && r.Target != "query" && r.Target != "user_agent" && r.Target != "method" {
			return errors.New("匹配字段无效")
		}
		if r.Operator != "contains" && r.Operator != "prefix" && r.Operator != "equals" {
			return errors.New("匹配方式无效")
		}
		if r.Action != "block" && r.Action != "log" {
			return errors.New("规则动作无效")
		}
	}
	return nil
}
