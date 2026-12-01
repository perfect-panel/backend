package v2board

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	account "github.com/perfect-panel/backend/internal/module/identity/entity/user"
)

func TestDraft(t *testing.T) {
	d := &draft{At: 1796000000, Kind: 'n', Plan: 20005, Sub: 9944, Quantity: 12, Coupon: "a_b 优惠"}
	got, ok := parseDraft(d.String())
	if !ok || *got != *d {
		t.Fatalf("%v %v", got, ok)
	}
	for _, bad := range []string{"", "2026113012345678", "Dx_1_1_1_1_", "Dp_1_1_1_-1_", "Dp_1_1_1_1_zz", "Dp_1_1_1"} {
		if _, ok := parseDraft(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestPlan(t *testing.T) {
	p := plan{UnitPrice: 2000, UnitTime: "Month", ShowUnit: true}
	for _, x := range []struct {
		q int64
		d float64
	}{{3, 100}, {6, 90}, {12, 78.333334}} {
		p.Discount = append(p.Discount, struct {
			Quantity int64   `json:"quantity"`
			Discount float64 `json:"discount"`
		}{x.q, x.d})
	}
	m := p.v2(1)
	for k, want := range map[string]any{"month_price": int64(2000), "quarter_price": int64(6000), "half_year_price": int64(10800), "year_price": int64(18800), "onetime_price": nil} {
		if m[k] != want {
			t.Errorf("%s=%v want %v", k, m[k], want)
		}
	}
	one := (&plan{UnitPrice: 18800, UnitTime: "NoLimit", Replacement: 18800}).v2(4)
	if one["month_price"] != nil || one["onetime_price"] != int64(18800) || one["reset_price"] != nil {
		t.Error(one)
	}
}

func TestContent(t *testing.T) {
	if got := content("- 流量: <1G>\n- ~~解锁~~"); got != `[{"feature":"流量: <1G>","support":true},{"feature":"解锁","support":false}]` {
		t.Error(got)
	}
	if got := content("plain"); got != "plain" {
		t.Error(got)
	}
}

func TestPrimaryAndResetDay(t *testing.T) {
	l := []subscription{{ID: 1, Status: 3, Start: 9}, {ID: 2, Status: 1, Start: 1}, {ID: 3, Status: 1, Start: 5}, {ID: 4, Status: 2, Start: 7}}
	if p := primary(l); p.ID != 3 {
		t.Error(p.ID)
	}
	if primary(nil) != nil {
		t.Error("none")
	}
	loc := time.FixedZone("CST", 8*3600)
	s := &server{loc: loc, now: func() time.Time { return time.Date(2026, 11, 29, 23, 0, 0, 0, loc) }}
	sub := &subscription{Start: time.Date(2026, 11, 4, 10, 0, 0, 0, loc).UnixMilli(), Expire: time.Date(2026, 12, 4, 10, 0, 0, 0, loc).UnixMilli(), Plan: plan{ResetCycle: 2}}
	if d := s.resetDay(sub); d != 5 {
		t.Error(d)
	}
	sub.Expire = 0
	if s.resetDay(sub) != nil {
		t.Error("forever")
	}
}

func TestPlanByYear(t *testing.T) {
	p := plan{UnitPrice: 12000, UnitTime: "Year", ShowUnit: true}
	p.Discount = append(p.Discount, struct {
		Quantity int64   `json:"quantity"`
		Discount float64 `json:"discount"`
	}{2, 99.995834})
	m := p.v2(1)
	for k, want := range map[string]any{"month_price": nil, "quarter_price": nil, "half_year_price": nil, "year_price": int64(12000), "two_year_price": int64(23999), "three_year_price": nil} {
		if m[k] != want {
			t.Errorf("%s=%v want %v", k, m[k], want)
		}
	}
	if period(&p, 1, 2) != "two_year_price" || period(&p, 1, 1) != "year_price" || period(&plan{UnitTime: "Month"}, 1, 36) != "three_year_price" {
		t.Error("period")
	}
	// a plan without a month price does not offer one
	q := plan{UnitPrice: 1667, UnitTime: "Month"}
	if q.v2(1)["month_price"] != nil {
		t.Error("synthetic unit offered")
	}
}

func TestDraftKeysBelongToOneBuyerAndOneDraft(t *testing.T) {
	d := draft{At: 1000, Kind: 'p', Plan: 1, Quantity: 1, Nonce: "00000000000000000000000000000001"}
	ctx := account.NewContext(t.Context(), &account.User{Id: 42})
	key, err := d.key(ctx)
	if err != nil {
		t.Fatal(err)
	}
	parsed, ok := parseDraft(d.String())
	if !ok {
		t.Fatal("issued draft did not round-trip")
	}
	retry, err := parsed.key(ctx)
	if err != nil || retry != key {
		t.Fatal("retry key changed")
	}
	other, err := d.key(account.NewContext(t.Context(), &account.User{Id: 43}))
	if err != nil || other == key {
		t.Fatal("buyers share the same draft key")
	}
	d.Nonce = "00000000000000000000000000000002"
	second, err := d.key(ctx)
	if err != nil || second == key {
		t.Fatal("two orders within one second share a key")
	}
	if _, err := d.key(t.Context()); err == nil {
		t.Fatal("anonymous draft was accepted")
	}
}

func TestLegacySubscriptionURLsRoundTripOpaqueTokens(t *testing.T) {
	const token = "stored+token&with#fragment"
	var reset bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch r.URL.Path {
		case "/v1/public/user/subscribe":
			rows := []M{{"id": 7, "status": 1, "token": token}}
			if reset {
				rows = append([]M{{"id": 8, "start_time": 20, "status": 1, "token": "different-subscription"}}, rows...)
			}
			data = M{"list": rows}
		case "/v1/public/user/subscribe_token":
			reset = true
		default:
			data = M{}
		}
		_ = json.NewEncoder(w).Encode(M{"code": 200, "data": data})
	}))
	defer upstream.Close()
	s := server{upstream: upstream.URL, client: upstream.Client(), now: time.Now, loc: time.UTC, cfg: Settings{SubURL: "https://sub.example/old?token="}}
	r := &request{Request: httptest.NewRequest(http.MethodGet, "/", nil)}
	res, err := s.getSubscribe(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	resetRes, err := s.resetSecurity(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	for _, href := range []any{res["data"].(M)["subscribe_url"], resetRes["data"]} {
		u, err := url.Parse(href.(string))
		if err != nil || u.Query().Get("token") != token || u.Fragment != "" {
			t.Fatalf("incorrect subscription URL: %v", href)
		}
	}
}
