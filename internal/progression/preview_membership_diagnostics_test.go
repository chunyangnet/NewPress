package progression

import "testing"

func TestPreviewMembershipDiagnostics(t *testing.T) {
	cfg := DefaultSettings()
	cfg.Membership.Enabled = false
	cfg.Membership.Plans[0].Tier = 101
	preview := AnalyzeSettings(cfg, PreviewContext{})
	tierErrors, pausedWarnings := 0, 0
	for _, issue := range preview.Issues {
		switch issue.Code {
		case "membership.tier_invalid":
			if issue.Field == "membership.plans[0].tier" && issue.Severity == "error" {
				tierErrors++
			}
		case "membership.benefits_paused":
			if issue.Severity == "warning" {
				pausedWarnings++
			}
		}
	}
	if tierErrors != 1 || pausedWarnings != 1 {
		t.Errorf("invalid tier errors = %d, paused multiplier warnings = %d", tierErrors, pausedWarnings)
	}
	for _, m := range preview.Metrics {
		if m.Key == "membership.max_percent" && m.Value != "100%" {
			t.Errorf("inactive membership contributes to effective rate: %s", m.Value)
		}
	}
	for i := range cfg.Membership.Plans {
		cfg.Membership.Plans[i].ExperiencePercent = 100
	}
	if previewCode(AnalyzeSettings(cfg, PreviewContext{}).Issues, "membership.benefits_paused") {
		t.Fatal("no multiplier exceeds the standard rate")
	}
}
