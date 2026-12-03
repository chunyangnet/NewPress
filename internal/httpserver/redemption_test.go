package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/commerce"
)

func TestRedemptionReaderAndAdminBoundaries(t *testing.T) {
	s, h, manager, _, ownerCookie, owner := newPersistentAdminTestServer(t)
	_, _, coin := commerceHTTPStore(t, s)
	_, readerCookie, reader := createAndLoginTestUser(t, manager, owner, "voucher-reader", "voucher@example.test", "兑换读者", "subscriber")
	const admin = "https://example.test/api/v1/admin/redemptions"
	const user = "https://example.test/api/v1/social/redemptions"
	for _, c := range []struct {
		url    string
		cookie *http.Cookie
		status int
	}{{admin, nil, 401}, {user, nil, 401}, {admin, readerCookie, 403}, {"https://example.test/admin/redemptions/", readerCookie, 403}} {
		r := serveContentAPI(h, c.cookie, "GET", c.url, "", nil)
		if r.Code != c.status {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	in := `{"kind":"currency","key":"main","title":"测试礼券","amount":"1.25","count":1,"limit":1,"valid_days":1,"request_id":"test-http-redemption-issue"}`
	check := func(name string, status int, got int, body string) {
		t.Helper()
		if got != status {
			t.Fatalf("%s: %d %s", name, got, body)
		}
	}
	header := authenticatedAPIHeaders(owner)
	delete(header, "X-CSRF-Token")
	r := serveContentAPI(h, ownerCookie, "POST", admin, in, header)
	check("csrf", 403, r.Code, r.Body.String())
	r = serveContentAPI(h, ownerCookie, "POST", admin, in, authenticatedAPIHeaders(owner))
	check("issue", 200, r.Code, r.Body.String())
	var issued struct {
		Codes []string `json:"codes"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &issued); err != nil || len(issued.Codes) != 1 {
		t.Fatal(err)
	}
	code := issued.Codes[0]
	r = serveContentAPI(h, ownerCookie, "GET", admin, "", nil)
	check("list", 200, r.Code, r.Body.String())
	if strings.Contains(r.Body.String(), code) || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("private code leaked or cacheable")
	}
	body := `{"code":"` + code + `"}`
	r = serveContentAPI(h, readerCookie, "POST", user+"/preview", body, authenticatedAPIHeaders(reader))
	check("preview", 200, r.Code, r.Body.String())
	if !strings.Contains(r.Body.String(), `"claimed":false`) {
		t.Fatal(r.Body.String())
	}
	if balance, err := coin.Balance(t.Context(), reader.UserID); err != nil || balance != 0 {
		t.Fatal("preview credited", balance, err)
	}
	codes, history, err := s.commerce.RedemptionOverview(t.Context())
	if err != nil || len(codes) != 1 || codes[0].Used != 0 || len(history) != 0 {
		t.Fatal("preview consumed capacity or wrote a receipt", codes, history, err)
	}
	r = serveContentAPI(h, readerCookie, "POST", user, strings.Replace(body, "}", `,"user_id":"1"}`, 1), authenticatedAPIHeaders(reader))
	check("caller overrides", 400, r.Code, r.Body.String())
	header = authenticatedAPIHeaders(reader)
	header["Origin"] = "https://other.example"
	r = serveContentAPI(h, readerCookie, "POST", user, body, header)
	check("origin", 403, r.Code, r.Body.String())
	for _, replay := range []string{"false", "true"} {
		r = serveContentAPI(h, readerCookie, "POST", user, body, authenticatedAPIHeaders(reader))
		check("redeem", 200, r.Code, r.Body.String())
		if !strings.Contains(r.Body.String(), `"replayed":`+replay) {
			t.Fatal(r.Body.String())
		}
	}
	r = serveContentAPI(h, readerCookie, "POST", user+"/preview", body, authenticatedAPIHeaders(reader))
	check("claimed preview", 200, r.Code, r.Body.String())
	if !strings.Contains(r.Body.String(), `"claimed":true`) {
		t.Fatal(r.Body.String())
	}
	r = serveContentAPI(h, ownerCookie, "POST", user+"/preview", body, authenticatedAPIHeaders(owner))
	check("exhausted preview for another user", 409, r.Code, r.Body.String())
	bal, err := coin.Balance(t.Context(), reader.UserID)
	if err != nil || bal != 125 {
		t.Fatal(bal, err)
	}
	r = serveContentAPI(h, ownerCookie, "GET", user, "", nil)
	if !strings.Contains(r.Body.String(), `"history":[]`) {
		t.Fatal(r.Body.String())
	}
	r = serveContentAPI(h, readerCookie, "GET", user, "", nil)
	if !strings.Contains(r.Body.String(), "测试礼券") || strings.Contains(r.Body.String(), code) {
		t.Fatal(r.Body.String())
	}
}

func TestRedemptionRetryRequiresOwnedClaimAndCSRF(t *testing.T) {
	s, h, manager, _, ownerCookie, owner := newPersistentAdminTestServer(t)
	service, _, coin := commerceHTTPStore(t, s)
	_, readerCookie, reader := createAndLoginTestUser(t, manager, owner, "retry-reader", "retry@example.test", "重试读者", "subscriber")
	codes, err := service.IssueCodes(t.Context(), owner.UserID, commerce.IssueCodesInput{Title: "待到账礼", Kind: "currency", Key: "main", Amount: "0.25", Count: 1, Limit: 1, RequestID: commerce.NewID()})
	if err != nil {
		t.Fatal(err)
	}
	catalog := service.Currencies
	service.Currencies = nil
	_, _, err = service.RedeemCode(t.Context(), reader.UserID, codes[0])
	service.Currencies = catalog
	if !errors.Is(err, commerce.ErrUnavailable) {
		t.Fatal("expected pending claim", err)
	}
	history, err := service.RedemptionHistory(t.Context(), reader.UserID)
	if err != nil || len(history) != 1 || !history[0].Pending {
		t.Fatal(history, err)
	}
	url := "https://example.test/api/v1/social/redemptions/" + history[0].ID + "/retry"
	for _, attempt := range []struct {
		cookie  *http.Cookie
		body    string
		headers map[string]string
		status  int
	}{
		{nil, "{}", authenticatedAPIHeaders(reader), 401},
		{ownerCookie, "{}", authenticatedAPIHeaders(owner), 409},
		{readerCookie, "{}", nil, 403},
		{readerCookie, `{"user_id":"1"}`, authenticatedAPIHeaders(reader), 400},
	} {
		got := serveContentAPI(h, attempt.cookie, "POST", url, attempt.body, attempt.headers)
		if got.Code != attempt.status {
			t.Fatalf("expected %d: %d %s", attempt.status, got.Code, got.Body.String())
		}
	}
	if balance, err := coin.Balance(t.Context(), reader.UserID); err != nil || balance != 0 {
		t.Fatal("rejected request settled a claim", balance, err)
	}
	for _, replay := range []bool{false, true} {
		got := serveContentAPI(h, readerCookie, "POST", url, "{}", authenticatedAPIHeaders(reader))
		var data struct {
			Receipt  commerce.RedemptionRecord `json:"receipt"`
			Replayed bool                      `json:"replayed"`
		}
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &data) != nil || data.Receipt.ID != history[0].ID || data.Receipt.Pending || data.Replayed != replay {
			t.Fatal(got.Code, got.Body.String())
		}
		if got.Header().Get("Cache-Control") != "no-store" || strings.Contains(got.Body.String(), codes[0]) {
			t.Fatal("retry receipt exposed bearer code or allowed caching")
		}
	}
	if balance, err := coin.Balance(t.Context(), reader.UserID); err != nil || balance != 25 {
		t.Fatal("retry balance", balance, err)
	}
}

func TestRedemptionAdminFiltersStatusBeforePagination(t *testing.T) {
	s, h, _, _, ownerCookie, owner := newPersistentAdminTestServer(t)
	service, _, _ := commerceHTTPStore(t, s)
	codes, err := service.IssueCodes(t.Context(), owner.UserID, commerce.IssueCodesInput{Title: "筛选礼", Kind: "currency", Key: "main", Amount: "0.01", Count: 34, Limit: 1, RequestID: commerce.NewID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = service.RedeemCode(t.Context(), owner.UserID, codes[0]); err != nil {
		t.Fatal(err)
	}
	if err = service.Backend.Update(t.Context(), func(st *commerce.State) error {
		var changed int
		for id, c := range st.Codes {
			if c.Used != 0 || changed == 2 {
				continue
			}
			if changed == 0 {
				c.Disabled = true
			} else {
				c.Created = time.Now().Add(-48 * time.Hour)
				c.Expires = c.Created.Add(time.Hour)
			}
			st.Codes[id] = c
			changed++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const endpoint = "https://example.test/api/v1/admin/redemptions"
	for _, test := range []struct {
		query, status string
		total, count  int
	}{
		{"status=available", "available", 31, 30},
		{"status=available&page=2", "available", 31, 1},
		{"status=exhausted", "exhausted", 1, 1},
		{"status=disabled", "disabled", 1, 1},
		{"status=expired", "expired", 1, 1},
		{"status=available&q=missing", "available", 0, 0},
	} {
		got := serveContentAPI(h, ownerCookie, "GET", endpoint+"?"+test.query, "", nil)
		var data struct {
			Codes []commerce.RedemptionCodeView `json:"codes"`
			Total int                           `json:"total"`
		}
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &data) != nil || data.Total != test.total || len(data.Codes) != test.count {
			t.Fatalf("%s: %d %s", test.query, got.Code, got.Body.String())
		}
		for _, code := range data.Codes {
			if code.Status != test.status {
				t.Fatal("wrong status in filtered page", code)
			}
		}
	}
	got := serveContentAPI(h, ownerCookie, "GET", endpoint+"?status=unknown", "", nil)
	if got.Code != 422 {
		t.Fatal("unrecognized status accepted", got.Code, got.Body.String())
	}
}
