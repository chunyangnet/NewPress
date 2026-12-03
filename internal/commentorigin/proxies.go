package commentorigin

import (
	"errors"
	"net/netip"
	"strings"
	"unicode"

	"newpress.local/newpress/internal/safehttp"
)

// ParseTrustedProxies accepts individual proxy hosts, never a network-wide grant.
// The administrator's original text is retained so save receipts match the draft.
func ParseTrustedProxies(value string) ([]netip.Prefix, error) {
	if len(value) > 4096 {
		return nil, errors.New("可信代理地址不能超过 4096 字节")
	}
	items := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(items) > 64 {
		return nil, errors.New("最多填写 64 个可信代理地址")
	}
	var prefixes []netip.Prefix
	seen := make(map[netip.Addr]bool)
	for _, item := range items {
		address, err := netip.ParseAddr(item)
		if err != nil {
			prefix, prefixErr := netip.ParsePrefix(item)
			if prefixErr != nil || prefix.Bits() != prefix.Addr().BitLen() {
				return nil, errors.New("请填写单个代理 IP，每行一个；仅支持 IPv4 /32 或 IPv6 /128，不接受整个网段")
			}
			address = prefix.Addr()
		}
		if address.Zone() != "" {
			return nil, errors.New("代理地址不能包含网络接口标识")
		}
		address = address.Unmap()
		if !address.IsPrivate() && !address.IsLoopback() && !safehttp.PublicIP(address) {
			return nil, errors.New("代理地址必须是有效的内网、回环或公网单播 IP")
		}
		if !seen[address] {
			prefixes = append(prefixes, netip.PrefixFrom(address, address.BitLen()))
			seen[address] = true
		}
	}
	return prefixes, nil
}
