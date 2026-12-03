package waf

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Input struct {
	IP        string `json:"ip"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Query     string `json:"query"`
	UserAgent string `json:"user_agent"`
	Body      string `json:"body"`
	Boundary  string `json:"-"`
}

type Decision struct {
	Action   string `json:"action"`
	RuleID   string `json:"rule_id"`
	RuleName string `json:"rule_name"`
	Severity string `json:"severity"`
	Reason   string `json:"reason"`
}

var signatures = map[string]*regexp.Regexp{
	"sqli":      regexp.MustCompile(`(?i)(?:\bunion\s+(?:all\s+)?select\b|\b(?:sleep|benchmark|pg_sleep)\s*\(|\bwaitfor\s+delay\b|\b(?:or|and)\s+(?:1\s*=\s*1|['"]\w*['"]\s*=\s*['"]\w*['"])|;\s*(?:drop|truncate|alter)\s+(?:table|database)\b|\bselect\b.{0,120}\bfrom\s+(?:information_schema|pg_catalog)\b)`),
	"xss":       regexp.MustCompile(`(?i)(?:<\s*(?:script|iframe|object|embed)\b|<[^>]{0,256}\bon[a-z]+\s*=|(?:javascript|vbscript)\s*:|data\s*:\s*text/html)`),
	"traversal": regexp.MustCompile(`(?i)(?:\.\.[/\\]|/etc/(?:passwd|shadow)|[/\\]windows[/\\](?:win\.ini|system32))`),
	"command":   regexp.MustCompile("(?i)(?:[;|`]\\s*(?:curl|wget|bash|sh|cmd|powershell|whoami|cat|nc|id)(?:\\s|$)|\\$\\(\\s*(?:curl|wget|bash|sh|whoami|cat|id)\\b|\\b(?:exec|system|passthru|shell_exec)\\s*\\()"),
	"sensitive": regexp.MustCompile(`(?i)(?:^|/)(?:\.env(?:\.[^/]*)?|\.git(?:/.*)?|\.svn(?:/.*)?|wp-config\.php(?:\.(?:bak|old|save))?|[^/]+\.(?:sql|sql\.gz|sqlite|sqlite3|db\.bak))$`),
	"scanner":   regexp.MustCompile(`(?i)\b(?:sqlmap|nikto|nuclei|masscan|zgrab|acunetix|nessus|dirbuster)\b`),
}

var sqlComments = regexp.MustCompile(`/\*[^*]*\*+(?:[^/*][^*]*\*+)*/`)

func normalize(value string) string {
	for i := 0; i < 3; i++ {
		next, err := url.QueryUnescape(value)
		if err != nil || next == value {
			break
		}
		value = next
	}
	return html.UnescapeString(value)
}

func decision(s Settings, id, name, severity, reason, action string) Decision {
	if s.Mode == "observe" && action == "block" {
		action = "log"
	}
	return Decision{action, id, name, severity, reason}
}

func builtin(s Settings, id, reason string) Decision {
	for _, rule := range Rules() {
		if rule.ID == id {
			return decision(s, id, rule.Name, rule.Severity, reason, "block")
		}
	}
	return Decision{Action: "allow"}
}

// Evaluate is side-effect free. Simulations do not affect counters or rate state.
func Evaluate(s Settings, in Input, now time.Time) Decision {
	address, _ := netip.ParseAddr(in.IP)
	allowed := false
	for _, entry := range s.Access {
		if !entry.Expires.IsZero() && !now.Before(entry.Expires) {
			continue
		}
		p, err := Network(entry.Network)
		if err != nil || !p.Contains(address.Unmap()) {
			continue
		}
		if entry.Action == "deny" {
			return decision(s, "ip-deny", "IP 访问控制", "high", "来源地址命中阻止名单", "block")
		}
		allowed = true
	}
	if allowed {
		return Decision{Action: "allow", RuleID: "ip-allow", RuleName: "IP 放行名单", Reason: "来源地址命中放行名单"}
	}
	if s.Rules["protocol"] {
		if in.Boundary != "" {
			return builtin(s, "protocol", in.Boundary)
		}
		if len(in.Path)+len(in.Query) > 16384 {
			return builtin(s, "protocol", "URL 超出 16 KiB 检查边界")
		}
		if in.Method == "TRACE" || in.Method == "TRACK" || in.Method == "CONNECT" {
			return builtin(s, "protocol", "不允许此请求方法")
		}
	}
	path, query := normalize(in.Path), normalize(in.Query)
	result := Decision{Action: "allow", Reason: "未命中当前规则"}
	for _, r := range s.Custom {
		if !r.Enabled {
			continue
		}
		value := map[string]string{"path": path, "query": query, "user_agent": in.UserAgent, "method": in.Method}[r.Target]
		matched := r.Operator == "contains" && strings.Contains(value, r.Value) || r.Operator == "prefix" && strings.HasPrefix(value, r.Value) || r.Operator == "equals" && value == r.Value
		if matched {
			d := decision(s, "custom:"+r.ID, r.Name, "medium", "命中自定义规则（"+r.Target+"）", r.Action)
			if r.Action == "block" {
				return d
			}
			result = d
		}
	}
	parts := []string{path, query, normalize(in.Body)}
	// Decode JSON strings too, so \u003cscript and escaped separators receive
	// the same inspection as their plain text representation.
	var document any
	if in.Body != "" && json.Unmarshal([]byte(in.Body), &document) == nil {
		var walk func(any)
		walk = func(v any) {
			switch x := v.(type) {
			case string:
				parts = append(parts, normalize(x))
			case []any:
				for _, child := range x {
					walk(child)
				}
			case map[string]any:
				for key, child := range x {
					parts = append(parts, normalize(key))
					walk(child)
				}
			}
		}
		walk(document)
	}
	for _, id := range []string{"sensitive", "scanner", "sqli", "xss", "traversal", "command"} {
		if !s.Rules[id] {
			continue
		}
		candidates := parts
		if id == "sensitive" {
			candidates = []string{path}
		}
		if id == "scanner" {
			candidates = []string{in.UserAgent}
		}
		for _, value := range candidates {
			if id == "sqli" {
				value = sqlComments.ReplaceAllString(value, " ")
			}
			if signatures[id].MatchString(value) {
				return builtin(s, id, "请求包含此规则识别的攻击特征")
			}
		}
	}
	return result
}

type restoredBody struct {
	io.Reader
	io.Closer
}

func readInput(r *http.Request, ip string, limit int) Input {
	in := Input{IP: ip, Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, UserAgent: r.UserAgent()}
	if r.Body == nil || r.Body == http.NoBody {
		return in
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	// Binary uploads are streamed untouched; their URLs and client still pass
	// through access, rate and signature checks. Do not consume multipart bodies.
	if strings.HasPrefix(mediaType, "multipart/") || mediaType == "application/octet-stream" || strings.HasPrefix(mediaType, "image/") || strings.HasPrefix(mediaType, "video/") || strings.HasPrefix(mediaType, "audio/") {
		return in
	}
	if encoding := r.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		in.Boundary = "文本请求体使用了不支持的压缩编码"
		return in
	}
	original := r.Body
	data, err := io.ReadAll(io.LimitReader(original, int64(limit)+1))
	r.Body = restoredBody{io.MultiReader(bytes.NewReader(data), original), original}
	if err != nil {
		in.Boundary = "文本请求体读取不完整"
	}
	if len(data) > limit {
		in.Boundary = "文本请求体超出配置的检查上限"
		data = data[:limit]
	}
	in.Body = string(data)
	return in
}
