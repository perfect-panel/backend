package convert

import (
	"database/sql"
	"fmt"
	"math/rand"
	"os/exec"
	"strings"
	"testing"
	"time"

	conf "github.com/perfect-panel/backend/internal/infra/v2boardcfg"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
)

func planRow(prices map[string]int64) v2b.Row {
	cols := []string{"id"}
	vals := []sql.NullString{{String: "1", Valid: true}}
	for _, p := range append([]string{"onetime_price"}, "month_price", "quarter_price", "half_year_price", "year_price", "two_year_price", "three_year_price") {
		cols = append(cols, p)
		v, ok := prices[p]
		vals = append(vals, sql.NullString{String: fmt.Sprint(v), Valid: ok})
	}
	return v2b.NewTable("v2_plan", cols, [][]sql.NullString{vals}).Row(0)
}

// Every price list whose price per month never rises with the period comes
// out exact; any other is reported, never silently different.
func TestPricingProperty(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	exact, reported := 0, 0
	for range 20000 {
		prices := map[string]int64{}
		month := 1 + r.Int63n(1_000_000)
		per := float64(month)
		falling := r.Intn(2) == 0
		for _, p := range Periods {
			if r.Intn(3) == 0 {
				continue
			}
			if falling {
				per *= 0.7 + 0.3*r.Float64()
			} else {
				per = float64(month) * (0.3 + r.Float64())
			}
			prices[p.Col] = int64(per * float64(p.Months))
		}
		if len(prices) == 0 {
			continue
		}
		pr, problems, _, _ := NewPricing(planRow(prices))
		wrong := false
		for c, want := range prices {
			got := Price(pr.UnitPrice, pr.Quantity[c], pr.Tiers)
			if got != want {
				wrong = true
			}
		}
		if wrong != (len(problems) > 0) {
			t.Fatalf("%v: wrong=%v problems=%v %+v", prices, wrong, problems, pr)
		}
		if wrong {
			reported++
			continue
		}
		exact++
		for _, x := range pr.Tiers {
			if f, _ := x.Discount.Float64(); f < 0 || f > 100 {
				t.Fatal(prices, pr)
			}
		}
	}
	if exact < 5000 || reported < 500 {
		t.Fatal("test is not looking at both outcomes", exact, reported)
	}
}

func TestPricingCases(t *testing.T) {
	for name, x := range map[string]struct {
		prices    map[string]int64
		unit      string
		price     int64
		tiers     string
		problems  int
		synthetic bool
	}{
		"same per month":      {map[string]int64{"month_price": 2000, "quarter_price": 6000}, "Month", 2000, "[{3 100}]", 0, false},
		"sixths":              {map[string]int64{"month_price": 2000, "year_price": 18800}, "Month", 2000, "[{12 78.333334}]", 0, false},
		"year only":           {map[string]int64{"year_price": 9900}, "Year", 9900, "[]", 0, false},
		"two and three":       {map[string]int64{"two_year_price": 30000, "three_year_price": 40000}, "Year", 15000, "[{2 100} {3 88.888889}]", 0, true},
		"quarter only":        {map[string]int64{"quarter_price": 100}, "Month", 34, "[{3 98.039216}]", 0, true},
		"longer is dearer":    {map[string]int64{"month_price": 100, "quarter_price": 200, "year_price": 1100}, "Month", 100, "[{3 66.666667} {12 91.666667}]", 1, false},
		"above list":          {map[string]int64{"month_price": 100, "quarter_price": 301}, "Month", 100, "[{3 100}]", 1, false},
		"free":                {map[string]int64{"month_price": 0, "year_price": 0}, "Month", 0, "[{12 100}]", 0, false},
		"free then paid":      {map[string]int64{"month_price": 0, "year_price": 5}, "Month", 0, "[{12 100}]", 1, false},
		"one-time":            {map[string]int64{"onetime_price": 5000}, "NoLimit", 5000, "[]", 0, false},
		"none":                {nil, "Month", 0, "[]", 0, false},
		"huge, many decimals": {map[string]int64{"month_price": 99_999_999, "three_year_price": 1_234_567_891}, "Month", 99_999_999, "", 0, false},
	} {
		pr, problems, _, synthetic := NewPricing(planRow(x.prices))
		if pr.Unit != x.unit || pr.UnitPrice != x.price || len(problems) != x.problems || synthetic != x.synthetic || x.tiers != "" && fmt.Sprint(pr.Tiers) != x.tiers {
			t.Errorf("%s: %+v %v %v", name, pr, problems, synthetic)
		}
	}
}

func TestAnchor(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := rand.New(rand.NewSource(2))
	for range 20000 {
		now := time.Date(2026, time.Month(1+r.Intn(48)), 1+r.Intn(28), r.Intn(24), r.Intn(60), 0, 0, loc)
		exp := now.Add(time.Duration(1+r.Int63n(86400*900)) * time.Second)
		a, ok := Anchor(1, exp, now, loc)
		if !ok || a.Day() != exp.In(loc).Day() || a.After(now) || now.Sub(a) > 93*24*time.Hour {
			t.Fatal(now, exp, a, ok)
		}
		if a, ok = Anchor(4, exp, now, loc); !ok || a.Day() != exp.In(loc).Day() || a.Month() != exp.In(loc).Month() || a.After(now) {
			t.Fatal("yearly", now, exp, a, ok)
		}
	}
	if Expire(false, 0) != 40000000 || Expire(true, 5) != 0 || Expire(false, 1800000000) != 1800000000 {
		t.Error("expire")
	}
}

func TestPasswordAlgo(t *testing.T) {
	const b = "$2y$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"
	for _, x := range []struct {
		algo, salt, hash, want string
		ok                     bool
	}{
		{"", "", b, "bcrypt", true}, {"", "", b[:59], "bcrypt", false}, {"", "", "", "bcrypt", false},
		{"", "", "$argon2id$v=19$m=65536,t=4,p=1$x$y", "argon2id", true}, {"", "", "$argon2i$v=19$x", "bcrypt", false},
		{"md5", "", "d41d8cd98f00b204e9800998ecf8427e", "md5", true}, {"md5", "", b, "md5", false},
		{"md5salt", "abc", "d41d8cd98f00b204e9800998ecf8427e", "md5salt", true}, {"md5salt", strings.Repeat("x", 21), "d41d8cd98f00b204e9800998ecf8427e", "md5salt", false},
		{"sha256", "", strings.Repeat("ab", 32), "sha256", true}, {"sha1", "", "x", "bcrypt", false},
	} {
		if got, _, ok := PasswordAlgo(x.algo, x.salt, x.hash); got != x.want || ok != x.ok {
			t.Errorf("%+v: %s %v", x, got, ok)
		}
	}
}

func TestDocument(t *testing.T) {
	for in, want := range map[string]string{
		`a {{siteName}} b`: `a S&lt; b`,
		`<button onclick="copy('{{subscribeUrl}}')">复制</button>`:                `<a href="/p">复制：前往「订阅」</a>`,
		`<a href='clash://install-config?url={{urlEncodeSubscribeUrl}}'>导入</a>`: `<a href="/p">导入：前往「订阅」</a>`,
		`[点这里](sub://{{safeBase64SubscribeUrl}})`:                               `<a href="/p">点这里：前往「订阅」</a>`,
		`地址: {{ subscribeUrl }}`:                                                `地址: <a href="/p">前往「订阅」</a>`,
		`<a href="https://x/y">不动</a>`:                                          `<a href="https://x/y">不动</a>`,
		`{{other}}`:                                                             `{{other}}`,
		`<a href="/one">一</a> 中间 <a href="clash://{{subscribeUrl}}">二</a>`:      `<a href="/one">一</a> 中间 <a href="/p">二：前往「订阅」</a>`,
	} {
		if got := Document(in, "S<", "/p", "订阅"); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestMarkdown(t *testing.T) {
	for in, want := range map[string]string{
		`[{"feature":"a","support":true},{"feature":"b\nc","support":"0"},{"feature":"d","support":"true"}]`: "- a\n- ~~b c~~\n- d",
		`<b>x</b>`: "<b>x</b>", ``: "", `[]`: "", `null`: "null", `{"a":1}`: `{"a":1}`,
	} {
		if got := Markdown(in); got != want {
			t.Errorf("%q -> %q", in, got)
		}
	}
}

// TestSS2022Key compares with v2board's own formula when PHP is installed.
func TestSS2022Key(t *testing.T) {
	k, ok := SS2022Key("2022-blake3-aes-128-gcm", 1700000000)
	if !ok || len(k) != 16 {
		t.Fatal(k, ok)
	}
	if _, ok := SS2022Key("2022-blake3-chacha20-poly1305", 1); ok {
		t.Error("chacha20 has no key in v2board")
	}
	if k, ok := SS2022Key("aes-128-gcm", 1); !ok || k != "" {
		t.Error(k, ok)
	}
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("no php")
	}
	out, err := exec.Command(php, "-r", `echo substr(md5(1700000000),0,16);`).Output()
	if err != nil || string(out) != k {
		t.Error(string(out), k, err)
	}
}

func TestPorts(t *testing.T) {
	for in, want := range map[string]string{"443": "443 ", "100-200": "100 100-200", "443,100-200": "443 443,100-200", "0": "err", "x": "err", "65536": "err", "": "err"} {
		p, hop, err := ports(in)
		got := fmt.Sprintf("%d %s", p, hop)
		if err != nil {
			got = "err"
		}
		if got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}

func TestDisabledPaymentWarningDoesNotHideAnEnabledUnsupportedPayment(t *testing.T) {
	cfg := &conf.Config{Timezone: "UTC"}
	if err := cfg.Finish(); err != nil {
		t.Fatal(err)
	}
	rows := [][]sql.NullString{}
	for _, v := range [][]string{{"1", "old", "0"}, {"2", "old", "1"}} {
		var row []sql.NullString
		for _, field := range v {
			row = append(row, sql.NullString{String: field, Valid: true})
		}
		rows = append(rows, row)
	}
	src := &v2b.Data{Tables: map[string]*v2b.Table{"v2_payment": v2b.NewTable("v2_payment", []string{"id", "payment", "enable"}, rows)}}
	for _, tc := range []struct {
		accept []string
		want   bool
	}{{nil, false}, {[]string{"payment-unsupported:1"}, false}, {[]string{"payment-unsupported:2"}, true}} {
		cfg.Accept = tc.accept
		got := Run(src, cfg, conf.Site{}, time.Now())
		var warn, block bool
		for _, issue := range got.Issues {
			if issue.Code != "payment-unsupported" {
				continue
			}
			switch issue.Level {
			case Warn:
				warn = len(issue.IDs) == 1
			case Block:
				block = len(issue.IDs) == 1 && issue.Accepted == tc.want
			}
		}
		if !warn || !block {
			t.Fatalf("incorrect warning or blocker for accept=%v", tc.accept)
		}
	}
}
