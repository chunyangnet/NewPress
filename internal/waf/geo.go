package waf

import (
	"errors"
	"net/netip"
	"strings"

	"newpress.local/newpress/internal/safehttp"
)

// GeoNetwork is an operator-supplied offline mapping, never a trust or access
// decision. No IP addresses are sent to an external geolocation service.
type GeoNetwork struct {
	Network string `json:"network"`
	Country string `json:"country"`
}

func validateGeo(entries []GeoNetwork) error {
	if len(entries) > 512 {
		return errors.New("地图最多支持 512 条本地网段映射")
	}
	seen := make(map[netip.Prefix]bool, len(entries))
	for _, entry := range entries {
		p, err := Network(entry.Network)
		if err != nil || !safehttp.PublicPrefix(p) {
			return errors.New("地理映射必须使用公网 IP 或网段，不能包含内网、保留或测试地址")
		}
		if len(entry.Country) != 2 || !strings.Contains(geoCountryCodes, " "+entry.Country+" ") {
			return errors.New("请选择有效的地图国家或地区代码")
		}
		if seen[p] {
			return errors.New("地理映射包含重复网段")
		}
		seen[p] = true
	}
	return nil
}

// Resolve once per distinct address on status reads, outside the traffic lock.
// Longest-prefix matching allows an operator to refine a broad mapping.
func annotateGeography(events []Event, entries []GeoNetwork) {
	index := make(map[netip.Prefix]string, len(entries))
	for _, entry := range entries {
		if p, err := Network(entry.Network); err == nil {
			index[p] = entry.Country
		}
	}
	cache := make(map[string]string)
	for i := range events {
		e := &events[i]
		country, found := cache[e.IP]
		if !found {
			if address, err := netip.ParseAddr(e.IP); err == nil && safehttp.PublicIP(address) {
				address = address.Unmap()
				for bits := address.BitLen(); bits >= 0; bits-- {
					if country = index[netip.PrefixFrom(address, bits).Masked()]; country != "" {
						break
					}
				}
			}
			cache[e.IP] = country
		}
		e.CountryCode = country
	}
}
