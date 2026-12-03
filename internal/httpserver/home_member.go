package httpserver

import (
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"newpress.local/newpress/internal/progression"
)

// The homepage needs display values, not the account ledger, purchase settings
// or a second implementation of level arithmetic and site timezone formatting.
type homeMemberView struct {
	UserID          string            `json:"user_id"`
	Text            map[string]string `json:"text"`
	Percent         int               `json:"percent"`
	CheckInDisabled bool              `json:"check_in_disabled"`
}

func homeMemberNumber(value int64) string {
	digits := strconv.FormatInt(value, 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

func homeMemberSummary(snap progression.Snapshot, zone string, now time.Time) homeMemberView {
	cfg, account := snap.Settings, snap.Account
	unit := cfg.Experience.Name
	if unit == "" {
		unit = "经验"
	}
	location, err := time.LoadLocation(strings.TrimSpace(zone))
	if err != nil || zone == "" || zone == "Local" {
		location = time.UTC
	}
	labels := map[string]string{
		"member-state": "社区成员", "member-plan": "", "member-description": "", "membership-until": "账号状态已同步",
		"level": "", "xp": "", "level-next": "",
		"checkin-amount": strconv.FormatInt(cfg.CheckIn.Amount, 10), "checkin-unit": unit,
		"checkin-label": "领取签到奖励", "checkin-meta": "", "checkin-note": "现在可以领取今日奖励。",
	}
	v := homeMemberView{UserID: strconv.FormatInt(account.UserID, 10), Text: labels}
	if cfg.Membership.Enabled {
		labels["member-state"], labels["membership-until"] = "社区成员 · 会员未开通", "会员尚未开通"
	}
	if snap.MembershipActive {
		labels["member-state"], labels["membership-until"] = "会员有效", ""
		for _, plan := range cfg.Membership.Plans {
			if plan.Key == account.Membership.Plan {
				labels["member-plan"], labels["member-description"] = plan.Name, plan.Description
				if plan.Name != "" {
					labels["member-state"] = plan.Name
				}
				break
			}
		}
		if !account.Membership.Until.IsZero() {
			labels["membership-until"] = "有效期至 " + account.Membership.Until.In(location).Format("2006.01.02")
		}
	}
	if level := snap.Level; level != nil {
		labels["level"], labels["xp"] = level.Name, homeMemberNumber(account.Experience)+" "+unit
		if labels["level"] == "" {
			labels["level"] = "成长等级"
		}
		labels["level-next"], v.Percent = "已达到当前最高等级", 100
		if next := snap.NextLevel; next != nil {
			remaining := max(0, next.Threshold-account.Experience)
			labels["level-next"] = "再获得 " + homeMemberNumber(remaining) + " " + unit + "升级为「" + next.Name + "」"
			if span := next.Threshold - level.Threshold; span > 0 {
				// Multiplying an int64 experience by 100 can overflow even when
				// the stored value and both thresholds are valid. Keep it exact.
				progress := big.NewInt(account.Experience - level.Threshold)
				progress.Mul(progress, big.NewInt(100)).Add(progress, big.NewInt(span/2)).Quo(progress, big.NewInt(span))
				switch {
				case progress.Sign() < 0:
					v.Percent = 0
				case progress.Cmp(big.NewInt(100)) > 0:
					v.Percent = 100
				default:
					v.Percent = int(progress.Int64())
				}
			}
		}
	}
	if !cfg.CheckIn.Enabled {
		v.CheckInDisabled = true
		labels["checkin-label"], labels["checkin-note"] = "签到暂未开放", "站点暂时没有开放签到。"
	} else if !snap.NextCheckIn.IsZero() && snap.NextCheckIn.After(now) {
		v.CheckInDisabled = true
		labels["checkin-label"], labels["checkin-note"] = "本轮已领取", "本轮奖励已经入账。"
		labels["checkin-meta"] = "下次可签：" + snap.NextCheckIn.In(location).Format("2006-01-02 15:04")
	} else if cfg.CheckIn.Mode == "calendar_day" {
		checkZone := cfg.CheckIn.Timezone
		if checkZone == "Asia/Shanghai" {
			checkZone = "北京时间"
		}
		labels["checkin-meta"] = "每天零点重置（" + checkZone + "）"
	} else {
		hours := cfg.CheckIn.IntervalHours
		if hours == 0 {
			hours = 24
		}
		labels["checkin-meta"] = "每 " + strconv.Itoa(hours) + " 小时可签到一次"
	}
	return v
}

func (s *Server) socialHomeMember(w http.ResponseWriter, r *http.Request) {
	p, ok := s.progressionUser(w, r, false)
	if !ok {
		return
	}
	if _, ok := s.strictAPIQuery(w, r, nil); !ok {
		return
	}
	if _, err := s.auth.GetUser(r.Context(), p.UserID); err != nil {
		s.progressionError(w, r, err)
		return
	}
	snap, err := s.progression.Store.Snapshot(r.Context(), p.UserID, 0)
	if err != nil {
		s.progressionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, homeMemberSummary(snap, s.siteSettings.Snapshot().Settings.Identity.Timezone, time.Now()))
}
