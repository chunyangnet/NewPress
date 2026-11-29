package httpserver

import (
	"context"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/update"
)

type updateExtensionItem struct {
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	Current        string `json:"current"`
	Target         string `json:"target"`
	ReviewRequired bool   `json:"review_required"`
}

type updateExtensionSummary struct {
	Kind       string                `json:"kind"`
	Configured bool                  `json:"configured"`
	Checked    time.Time             `json:"checked"`
	Checking   bool                  `json:"checking"`
	Busy       bool                  `json:"busy"`
	Error      string                `json:"error"`
	Installed  int                   `json:"installed"`
	Updates    int                   `json:"updates"`
	Items      []updateExtensionItem `json:"items"`
}

type updateCenterSnapshot struct {
	update.Snapshot
	Extensions []updateExtensionSummary `json:"extensions"`
}

// Automatic checks use the same reservation boundary as manual installs.
// Network work runs in the extension service after this short critical section.
func (s *Server) CheckExtensionUpdates(ctx context.Context, interval time.Duration) {
	s.versionMu.Lock()
	defer s.versionMu.Unlock()
	if s.updates == nil || s.extensions == nil || ctx.Err() != nil {
		return
	}
	// Re-read policy under the installation reservation: a saved interval or
	// disabled schedule may have changed since the scheduler tick.
	interval, err := s.updates.ScheduledInterval()
	if err != nil || interval <= 0 {
		return
	}
	s.extensions.CheckScheduled(ctx, interval)
}

func (s *Server) updateExtensionSummaries(p auth.Principal, readOnly bool) []updateExtensionSummary {
	result := []updateExtensionSummary{}
	for _, kind := range []string{"plugin", "theme"} {
		if !readOnly && !p.Can(extensionCapability(kind)) {
			continue
		}
		summary := updateExtensionSummary{Kind: kind, Items: []updateExtensionItem{}}
		if s.extensions == nil {
			summary.Error = "扩展更新服务尚未初始化"
			result = append(result, summary)
			continue
		}
		summary.Checking, summary.Busy = s.extensions.Checking(), s.extensions.Busy()
		snapshot, err := s.extensions.Snapshot(kind, "stable")
		if err != nil {
			summary.Error = "无法读取扩展版本，请进入版本与更新页面核对"
			result = append(result, summary)
			continue
		}
		summary.Configured, summary.Checked = snapshot.Market.Configured, snapshot.Market.Checked
		summary.Error, summary.Installed, summary.Updates = snapshot.Market.Error, snapshot.Installed, snapshot.Updates
		summary.Checking = summary.Checking || snapshot.Job.Action == "check" && snapshot.Job.Busy()
		if summary.Error == "" && !summary.Checked.IsZero() && !snapshot.Market.Expires.After(time.Now()) {
			summary.Error = "发行信息已过期，等待重新检查"
		}
		for _, card := range snapshot.Cards {
			if !card.HasUpdate || len(summary.Items) >= 5 {
				continue
			}
			for _, release := range card.Releases {
				if release.Allowed && release.Action == "update" {
					summary.Items = append(summary.Items, updateExtensionItem{
						Slug: card.Slug, Name: card.Name, Current: card.Current, Target: release.Version,
						ReviewRequired: len(release.AddedGrants) > 0 || len(release.AddedHosts) > 0 || release.SettingsChange || card.State.ReviewRequired,
					})
					break
				}
			}
		}
		result = append(result, summary)
	}
	return result
}
