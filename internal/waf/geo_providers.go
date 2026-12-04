package waf

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type GeoSettings struct {
	Enabled   bool     `json:"enabled"`
	Providers []string `json:"providers"`
}

type GeoSource struct {
	Provider    string `json:"provider"`
	Status      string `json:"status"`
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	Message     string `json:"message,omitempty"`
	DurationMS  int64  `json:"duration_ms"`
}

type GeoResult struct {
	IP          string      `json:"ip"`
	Status      string      `json:"status"`
	CountryCode string      `json:"country_code,omitempty"`
	Region      string      `json:"region,omitempty"`
	City        string      `json:"city,omitempty"`
	Score       int         `json:"score"`
	Confidence  string      `json:"confidence"`
	Agreement   int         `json:"agreement"`
	Responded   int         `json:"responded"`
	Sources     []GeoSource `json:"sources"`
	QueriedAt   time.Time   `json:"queried_at"`
	ExpiresAt   time.Time   `json:"expires_at"`
	Cached      bool        `json:"cached"`
}

type GeoProviderStatus struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Limit         string    `json:"limit"`
	Enabled       bool      `json:"enabled"`
	UsedToday     int       `json:"used_today"`
	CooldownUntil time.Time `json:"cooldown_until"`
	LastMessage   string    `json:"last_message"`
}

type geoProvider struct {
	id, name, limit, endpoint string
	interval                  time.Duration
	daily                     int
}

// Official docs checked 2026-12-03. Deliberately below provider quotas.
// FreeIPAPI: https://freeipapi.com (60/minute, 10/10 seconds).
// Country: https://country.is (10/second).
// ipwho.is: https://ipwhois.io/documentation (1,000/day, UTC).
var geoProviders = []geoProvider{
	{"freeipapi", "FreeIPAPI", "免费 60 次/分钟；本站最多 50 次/分钟", "https://free.freeipapi.com/api/v1/json/", 1200 * time.Millisecond, 0},
	{"countryis", "country.is", "免费 10 次/秒；本站最多 5 次/秒", "https://api.country.is/", 200 * time.Millisecond, 0},
	{"ipwhois", "ipwho.is", "免费 1,000 次/天；本站最多 900 次/天（UTC）", "https://ipwho.is/", 1200 * time.Millisecond, 900},
}

func defaultGeoSettings() GeoSettings {
	return GeoSettings{true, []string{"freeipapi", "countryis", "ipwhois"}}
}

func validateGeoSettings(settings GeoSettings) error {
	if len(settings.Providers) > len(geoProviders) || settings.Enabled && len(settings.Providers) == 0 {
		return errors.New("自动定位需要选择 1–3 个查询接口")
	}
	seen := map[string]bool{}
	for _, id := range settings.Providers {
		valid := false
		for _, p := range geoProviders {
			if id == p.id {
				valid = true
				break
			}
		}
		if !valid || seen[id] {
			return errors.New("IP 定位接口未知或重复")
		}
		seen[id] = true
	}
	return nil
}

func geoText(s string) string {
	runes := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)))
	if len(runes) > 100 {
		runes = runes[:100]
	}
	return string(runes)
}

func (p geoProvider) query(ctx context.Context, client *http.Client, address netip.Addr) (GeoSource, time.Duration) {
	source := GeoSource{Provider: p.id, Status: "error"}
	url := p.endpoint + address.String()
	if p.id == "countryis" {
		url += "?fields=city,subdivision"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		source.Message = "查询地址无效"
		return source, 5 * time.Minute
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "NewPress-WAF/1.2")
	start := time.Now()
	response, err := client.Do(request)
	source.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		source.Message = "接口连接失败"
		if ctx.Err() != nil {
			source.Message = "查询超时或已取消"
		}
		return source, time.Minute
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		if response.StatusCode == http.StatusNotFound {
			source.Status = "not_found"
			source.Message = "接口未收录该地址"
			return source, 0
		}
		source.Message = "接口返回 HTTP " + strconv.Itoa(response.StatusCode)
		cooldown := time.Minute
		if response.StatusCode == 429 {
			source.Status = "limited"
			source.Message = "接口限流，稍后自动恢复"
			cooldown = 15 * time.Minute
		}
		if response.StatusCode == 403 {
			cooldown = time.Hour
		}
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
			cooldown = max(cooldown, time.Duration(min(seconds, 86400))*time.Second)
		} else if until, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil {
			cooldown = max(cooldown, min(time.Until(until), 24*time.Hour))
		}
		return source, cooldown
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 32<<10+1))
	if err != nil || len(data) > 32<<10 {
		source.Message = "接口响应过大或无法读取"
		return source, time.Minute
	}
	var ip string
	switch p.id {
	case "freeipapi":
		var v struct {
			IP      string `json:"ipAddress"`
			Country string `json:"countryCode"`
			Region  string `json:"regionName"`
			City    string `json:"cityName"`
		}
		err = json.Unmarshal(data, &v)
		ip = v.IP
		source.CountryCode = v.Country
		source.Region = v.Region
		source.City = v.City
	case "countryis":
		var v struct {
			IP      string `json:"ip"`
			Country string `json:"country"`
			Region  string `json:"subdivision"`
			City    string `json:"city"`
		}
		err = json.Unmarshal(data, &v)
		ip = v.IP
		source.CountryCode = v.Country
		source.Region = v.Region
		source.City = v.City
	case "ipwhois":
		var v struct {
			IP      string `json:"ip"`
			Success bool   `json:"success"`
			Country string `json:"country_code"`
			Region  string `json:"region"`
			City    string `json:"city"`
		}
		err = json.Unmarshal(data, &v)
		if !v.Success {
			err = errors.New("unsuccessful lookup")
		}
		ip = v.IP
		source.CountryCode = v.Country
		source.Region = v.Region
		source.City = v.City
	}
	returned, parseErr := netip.ParseAddr(ip)
	source.CountryCode = strings.ToUpper(source.CountryCode)
	if err != nil || parseErr != nil || returned.Unmap() != address || !validGeoCountry(source.CountryCode) {
		source.CountryCode, source.Region, source.City = "", "", ""
		source.Message = "接口数据无效或 IP 不匹配"
		return source, time.Minute
	}
	source.Status = "ok"
	source.Region = geoText(source.Region)
	source.City = geoText(source.City)
	return source, 0
}

func validGeoCountry(code string) bool {
	return len(code) == 2 && strings.Contains(geoCountryCodes, " "+code+" ")
}

// This is an agreement heuristic for country attribution, not a calibrated
// probability. Providers may share datasets. Never use it for access decisions.
func geoConsensus(ip string, sources []GeoSource, now time.Time) GeoResult {
	r := GeoResult{IP: ip, Status: "unavailable", Confidence: "unknown", Sources: sources, QueriedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	votes := map[string]int{}
	for _, s := range sources {
		if s.Status == "ok" && validGeoCountry(s.CountryCode) {
			votes[s.CountryCode]++
			r.Responded++
		}
	}
	for country, count := range votes {
		if count > r.Agreement {
			r.CountryCode = country
			r.Agreement = count
		}
	}
	if r.Responded == 0 {
		return r
	}
	if r.Agreement*2 <= r.Responded {
		r.CountryCode = ""
		r.Status = "conflict"
		r.Confidence = "conflict"
		r.ExpiresAt = now.Add(time.Hour)
		return r
	}
	r.Status = "resolved"
	r.Score = map[int]int{1: 45, 2: 80, 3: 95}[r.Agreement] * r.Agreement / r.Responded
	r.Confidence = "low"
	if r.Score >= 80 {
		r.Confidence = "medium"
	}
	if r.Score >= 90 {
		r.Confidence = "high"
	}
	r.ExpiresAt = now.Add(time.Hour)
	if r.Responded == len(sources) && len(votes) == 1 {
		r.ExpiresAt = now.Add(24 * time.Hour)
	}
	if len(votes) > 1 {
		r.Status = "conflict"
		r.Confidence = "conflict"
	}
	// Region/city labels are supplementary and shown only when at least two
	// agreeing country sources return the same label; individual answers remain visible.
	for field := 0; field < 2; field++ {
		counts := map[string]int{}
		labels := map[string]string{}
		for _, s := range sources {
			if s.Status != "ok" || s.CountryCode != r.CountryCode {
				continue
			}
			v := s.Region
			if field == 1 {
				v = s.City
			}
			key := strings.ToLower(strings.TrimSpace(v))
			if key != "" {
				counts[key]++
				labels[key] = v
			}
		}
		for key, count := range counts {
			if count >= 2 && count*2 > r.Agreement {
				if field == 0 {
					r.Region = labels[key]
				} else {
					r.City = labels[key]
				}
			}
		}
	}
	return r
}
