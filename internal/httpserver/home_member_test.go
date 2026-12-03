package httpserver

import (
	"encoding/json"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/progression"
)

func TestHomeMemberSummaryExactExperienceAndSiteDates(t *testing.T) {
	snap := progression.Snapshot{Settings: progression.DefaultSettings(), Account: progression.Account{UserID: 7, Experience: 9007199254740993}, MembershipActive: true}
	snap.Settings.Membership.Enabled, snap.Settings.CheckIn.Enabled = true, true
	snap.Settings.Membership.Plans = []progression.Plan{{Key: "reader", Name: "阅读会员", Description: "每周专题"}}
	snap.Settings.Experience.Name = "经验值"
	snap.Account.Membership = progression.Membership{Plan: "reader", Until: time.Date(2099, 12, 31, 16, 0, 0, 0, time.UTC)}
	snap.Level = &progression.Level{Name: "常来常往", Threshold: 9007199254740992}
	snap.NextLevel = &progression.Level{Name: "热心分享", Threshold: 9007199254740994}
	snap.NextCheckIn = snap.Account.Membership.Until.Add(30 * time.Minute)
	v := homeMemberSummary(snap, "Asia/Shanghai", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if v.UserID != "7" || v.Percent != 50 || v.Text["xp"] != "9,007,199,254,740,993 经验值" || !strings.Contains(v.Text["level-next"], "再获得 1 经验值") {
		t.Fatalf("lost precision: %+v", v)
	}
	if v.Text["membership-until"] != "有效期至 2100.01.01" || v.Text["checkin-meta"] != "下次可签：2100-01-01 00:30" || !v.CheckInDisabled {
		t.Fatalf("incorrect site dates: %+v", v)
	}
	for _, test := range []struct {
		value, start, end int64
		percent           int
	}{
		{math.MaxInt64, 0, math.MaxInt64, 100}, {math.MaxInt64 - 1, math.MaxInt64 - 2, math.MaxInt64, 50},
		{1, 0, 8, 13}, {0, 1, 100, 0}, {100, 0, 50, 100},
	} {
		snap.Account.Experience, snap.Level.Threshold, snap.NextLevel.Threshold = test.value, test.start, test.end
		if got := homeMemberSummary(snap, "UTC", time.Now()).Percent; got != test.percent {
			t.Fatalf("progress %+v = %d", test, got)
		}
	}
	snap.NextCheckIn = time.Date(2027, 1, 1, 1, 30, 0, 0, time.UTC)
	for zone, expected := range map[string]string{"America/New_York": "2026-12-31 20:30", "Asia/Kathmandu": "2027-01-01 07:15", "invalid": "2027-01-01 01:30", "Local": "2027-01-01 01:30"} {
		if got := homeMemberSummary(snap, zone, time.Time{}).Text["checkin-meta"]; got != "下次可签："+expected {
			t.Fatalf("timezone %s = %s", zone, got)
		}
	}
}

func TestHomeMemberSummaryDisabledAndReadyStates(t *testing.T) {
	snap := progression.Snapshot{Settings: progression.DefaultSettings(), Account: progression.Account{UserID: 7}}
	snap.Settings.Membership.Enabled, snap.Settings.CheckIn.Enabled = false, false
	v := homeMemberSummary(snap, "UTC", time.Now())
	if !v.CheckInDisabled || v.Text["member-state"] != "社区成员" || v.Text["member-plan"] != "" || v.Text["level"] != "" || v.Text["checkin-label"] != "签到暂未开放" || v.Text["checkin-meta"] != "" {
		t.Fatalf("disabled state: %+v", v)
	}
	snap.Settings.CheckIn.Enabled, snap.Settings.Membership.Enabled = true, true
	snap.Settings.CheckIn.Mode, snap.Settings.CheckIn.Timezone = "calendar_day", "Asia/Shanghai"
	now := time.Now()
	for _, next := range []time.Time{{}, now, now.Add(-time.Minute)} {
		snap.NextCheckIn = next
		v = homeMemberSummary(snap, "UTC", now)
		if v.CheckInDisabled || v.Text["checkin-label"] != "领取签到奖励" || v.Text["checkin-meta"] != "每天零点重置（北京时间）" || v.Text["member-state"] != "社区成员 · 会员未开通" {
			t.Fatalf("ready state: %+v", v)
		}
	}
	snap.Settings.CheckIn.Mode, snap.Settings.CheckIn.IntervalHours = "interval", 12
	if got := homeMemberSummary(snap, "UTC", now).Text["checkin-meta"]; got != "每 12 小时可签到一次" {
		t.Fatal(got)
	}
}

func TestHomeMemberEndpointPrivateReadOnlyAndStrict(t *testing.T) {
	s, handler, manager, _, cookie, owner := newPersistentAdminTestServer(t)
	store, _, _ := progressionHTTPStore(t, s)
	_, readerCookie, reader := createAndLoginTestUser(t, manager, owner, "home-member-reader", "home-member@example.test", "首页读者", "subscriber")
	path := "https://example.test/api/v1/social/progression/home"
	if response := serveContentAPI(handler, nil, "GET", path, "", nil); response.Code != http.StatusUnauthorized {
		t.Fatal(response.Code)
	}
	for _, query := range []string{"?user_id=1", "?before=1", "?username=owner"} {
		if response := serveContentAPI(handler, readerCookie, "GET", path+query, "", nil); response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", query, response.Code)
		}
	}
	for _, test := range []struct {
		cookie *http.Cookie
		id     int64
	}{{cookie, owner.UserID}, {readerCookie, reader.UserID}} {
		before, err := store.Snapshot(t.Context(), test.id, 0)
		if err != nil {
			t.Fatal(err)
		}
		response := serveContentAPI(handler, test.cookie, "GET", path, "", nil)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Header().Get("Vary"), "Cookie") {
			t.Fatalf("private response: %d %v", response.Code, response.Header())
		}
		var data homeMemberView
		if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		if data.UserID != strconv.FormatInt(test.id, 10) || len(data.Text) != 12 {
			t.Fatalf("incomplete summary: %+v", data)
		}
		for _, excluded := range []string{`"entries"`, `"currencies"`, `"settings"`, `"pending_order"`, `"csrf_token"`, `"email"`} {
			if strings.Contains(response.Body.String(), excluded) {
				t.Fatalf("unnecessary private data %s", excluded)
			}
		}
		after, err := store.Snapshot(t.Context(), test.id, 0)
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatalf("GET mutated account: %v", err)
		}
	}
}
