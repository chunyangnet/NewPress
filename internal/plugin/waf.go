package plugin

import "context"

const WAF = "waf"

func WAFManifest() Manifest {
	manifest := wafAtlasManifest()
	manifest.Version = "1.2.0"
	manifest.Description = "应用层防护、攻击来源地图、IP 自动定位与多接口置信度分析。"
	manifest.Capabilities = append(manifest.Capabilities, "http.outbound")
	manifest.OutboundHosts = []string{"free.freeipapi.com", "api.country.is", "ipwho.is"}
	return manifest
}

func wafAtlasManifest() Manifest {
	return Manifest{Schema: 1, Slug: WAF, Name: "WAF 安全防护", Version: "1.1.0", Description: "应用层防护、攻击态势地图、多维交互分析、IP 访问控制与安全事件追踪。", Category: "tools", Tags: []string{"WAF", "安全", "访问控制", "防攻击"}, Author: "NewPress 官方", License: "Apache-2.0", NewPress: "builtin/waf-v1", Runtime: "builtin/waf-v1", Entry: "builtin.json", Capabilities: []string{"settings.read", "settings.write"}}
}

// Keep previously installed, exactly reviewed v1 descriptors valid when the
// host dashboard advances. Capabilities and runtime authorization stay exact.
func wafLegacyManifest() Manifest {
	manifest := wafAtlasManifest()
	manifest.Version = "1.0.0"
	manifest.Description = "应用层请求防护、观察模式、IP 访问控制、CC 限速与安全事件分析。"
	return manifest
}

// LifecycleRevision lets host integrations invalidate cached configuration when
// install, enable, disable, update or uninstall changes the local installation.
// It is not an authorization lease; acquire ActiveContext before executing.
func (m *Manager) LifecycleRevision(ctx context.Context, slug string) (uint64, error) {
	if err := m.mu.RLockContext(ctx); err != nil {
		return 0, err
	}
	defer m.mu.RUnlock()
	return m.generation[slug], nil
}
