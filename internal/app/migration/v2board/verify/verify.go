// Package verify compares an imported PPanel database with the v2board one it
// came from. It works from the raw rows of both and does not call the
// conversion, so that a mistake there cannot confirm itself.
package verify

import (
	"context"
	"crypto/md5" //nolint:gosec // G501: V2Board wire compatibility
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
	conf "github.com/perfect-panel/backend/internal/infra/v2boardcfg"
)

// Check is one comparison. IDs are the rows that differ, at most 20.
type Check struct {
	Name string   `json:"name"`
	Want string   `json:"want"`
	Got  string   `json:"got"`
	OK   bool     `json:"ok"`
	IDs  []string `json:"ids,omitempty"`
}

// Count is how many checks a complete run has.
const Count = 69

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type state struct {
	src    *v2b.Data
	cfg    *conf.Config
	site   conf.Site
	at     time.Time
	loc    *time.Location
	dst    map[string]*v2b.Table
	checks []Check

	users, dstUsers map[int64]v2b.Row
	plans, dstPlans map[int64]v2b.Row
	subs            map[int64]v2b.Row // by user
}

var columns = map[string][]string{
	"user":              {"id", "password", "algo", "salt", "refer_code", "referer_id", "referral_percentage", "only_first_purchase", "enable", "is_admin"},
	"user_auth_methods": {"id", "user_id", "auth_type", "auth_identifier", "verified"},
	"user_wallet":       {"user_id", "balance", "gift_amount", "commission"},
	"subscribe":         {"id", "name", "language", "description", "unit_price", "unit_time", "discount", "replacement", "inventory", "traffic", "speed_limit", "device_limit", "show", "sell", "allow_deduction", "reset_cycle", "show_original_price", "nodes", "node_tags"},
	"user_subscribe":    {"id", "user_id", "subscribe_id", "start_time", "expire_time", "finished_at", "traffic", "download", "upload", "token", "uuid", "status", "traffic_reset_at"},
	"order":             {"id", "user_id", "order_no", "type", "price", "amount", "gift_amount", "discount", "coupon", "commission", "commission_referer_id", "fee_amount", "trade_no", "status", "is_new", "method"},
	"coupon":            {"id", "code", "count", "type", "discount", "start_time", "expire_time", "user_limit", "subscribe", "enable"},
	"ticket":            {"id", "description", "user_id", "status"},
	"ticket_follow":     {"id", "ticket_id", "from", "content"},
	"document":          {"id", "title", "content", "show"},
	"announcement":      {"id", "title", "content", "show", "popup"},
	"servers":           {"id", "name", "address", "protocols"},
	"nodes":             {"id", "name", "tags", "port", "address", "server_id", "protocol", "enabled"},
	"payment":           {"id", "name", "platform", "domain", "config", "enable", "token"},
	"system":            {"id", "category", "key", "value"},
	"auth_method":       {"id", "method", "config", "enabled"},
}

// Run compares. at is the time of the import.
func Run(ctx context.Context, src *v2b.Data, db querier, cfg *conf.Config, site conf.Site, at time.Time) ([]Check, error) {
	s := &state{src: src, cfg: cfg, site: site, at: at, loc: cfg.Location(), dst: map[string]*v2b.Table{},
		users: map[int64]v2b.Row{}, dstUsers: map[int64]v2b.Row{}, plans: map[int64]v2b.Row{}, dstPlans: map[int64]v2b.Row{}, subs: map[int64]v2b.Row{}}
	for name, cols := range columns {
		t, err := v2b.Read(ctx, db, name, cols)
		if err != nil {
			return nil, err
		}
		s.dst[name] = t
	}
	for _, r := range src.T("v2_user").All() {
		s.users[r.ID()] = r
	}
	for _, r := range src.T("v2_plan").All() {
		s.plans[r.ID()] = r
	}
	for _, r := range s.dst["user"].All() {
		s.dstUsers[r.ID()] = r
	}
	for _, r := range s.dst["subscribe"].All() {
		s.dstPlans[r.ID()] = r
	}
	for _, r := range s.dst["user_subscribe"].All() {
		s.subs[r.Int("user_id")] = r
	}
	s.checkUsers()
	s.checkSubscriptions()
	s.checkPlans()
	s.checkNodes()
	s.checkOrders()
	s.checkContent()
	s.checkSettings()
	if len(s.checks) != Count {
		s.checks = append(s.checks, Check{Name: "所有检查都运行了", Want: strconv.Itoa(Count), Got: strconv.Itoa(len(s.checks))})
	}
	return s.checks, nil
}

// Failed returns the checks that did not pass.
func Failed(l []Check) []Check {
	var out []Check
	for _, c := range l {
		if !c.OK {
			out = append(out, c)
		}
	}
	return out
}

func (s *state) eq(name string, want, got any) {
	w, g := fmt.Sprint(want), fmt.Sprint(got)
	s.checks = append(s.checks, Check{Name: name, Want: w, Got: g, OK: w == g})
}

// each is a per-row check: bad collects the ids that differ, n is how many
// rows were compared.
type each struct {
	name string
	n    int
	ids  []string
}

func (e *each) test(ok bool, id any) {
	e.n++
	if !ok {
		e.ids = append(e.ids, fmt.Sprint(id))
	}
}

func (s *state) done(l ...*each) {
	for _, e := range l {
		s.checks = append(s.checks, Check{Name: e.name, Want: fmt.Sprintf("0 / %d", e.n), Got: fmt.Sprintf("%d / %d", len(e.ids), e.n), OK: len(e.ids) == 0, IDs: e.ids[:min(len(e.ids), 20)]})
	}
}

func sum(l []v2b.Row, f func(v2b.Row) int64) int64 {
	var n int64
	for _, r := range l {
		n += f(r)
	}
	return n
}

func where(l []v2b.Row, f func(v2b.Row) bool) []v2b.Row {
	return slices.DeleteFunc(slices.Clone(l), func(r v2b.Row) bool { return !f(r) })
}

func col(c string) func(v2b.Row) int64 { return func(r v2b.Row) int64 { return r.Int(c) } }

func (s *state) parse(v string) time.Time {
	if len(v) < 19 {
		return time.Time{}
	}
	t, _ := time.ParseInLocation("2006-01-02 15:04:05", v[:19], s.loc)
	return t
}

func (s *state) term(u v2b.Row) bool {
	return u.Null("expired_at") || u.Int("expired_at") > s.at.Unix()
}

// wantsSub: the user had, or still has, service in v2board.
func (s *state) wantsSub(u v2b.Row) bool {
	if _, ok := s.plans[u.Int("plan_id")]; ok {
		return true
	}
	return s.term(u) && u.Int("group_id") > 0 && u.Int("transfer_enable") > 0
}

func (s *state) checkUsers() {
	src, dst := s.src.T("v2_user").All(), s.dst["user"].All()
	s.eq("用户数", len(src), len(dst))
	emails, tele := map[int64]string{}, map[int64]string{}
	for _, r := range s.dst["user_auth_methods"].All() {
		switch r.Str("auth_type") {
		case "email":
			emails[r.Int("user_id")] = r.Str("auth_identifier")
		case "telegram":
			tele[r.Int("user_id")] = r.Str("auth_identifier")
		}
	}
	mail, pw, refer, tg, rate, code := &each{name: "邮箱（小写）"}, &each{name: "密码、算法与盐"}, &each{name: "邀请关系"}, &each{name: "Telegram 绑定"}, &each{name: "返佣比例与首单设置"}, &each{name: "邀请码唯一且 ≤ 20 字符"}
	ban, adm := &each{name: "封禁状态"}, &each{name: "管理员"}
	codes := map[string]int{}
	for _, r := range dst {
		codes[strings.ToLower(r.Str("refer_code"))]++
	}
	sysRate, sysFirst := s.site.Int("invite_commission", 10), s.site.Int("commission_first_time_enable", 1)
	for id, u := range s.users {
		d, ok := s.dstUsers[id]
		if !ok {
			mail.test(false, id)
			continue
		}
		mail.test(emails[id] == strings.ToLower(strings.TrimSpace(u.Str("email"))) && emails[id] != "", id)
		algo := u.Str("password_algo")
		salt := ""
		switch {
		case algo == "md5salt":
			salt = u.Str("password_salt")
		case algo == "" && strings.HasPrefix(u.Str("password"), "$argon2id$"):
			algo = "argon2id"
		case algo == "md5", algo == "sha256":
		default:
			algo = "bcrypt"
		}
		pw.test(d.Str("password") == u.Str("password") && d.Str("algo") == algo && d.Str("salt") == salt, id)
		inviter := u.Int("invite_user_id")
		if _, ok := s.users[inviter]; !ok {
			inviter = 0
		}
		refer.test(d.Int("referer_id") == inviter, id)
		want := ""
		if !u.Null("telegram_id") {
			want = u.Str("telegram_id")
		}
		tg.test(tele[id] == want, id)
		// what a referral of this user pays, in v2board and in PPanel
		wr, wf := u.Int("commission_rate"), sysFirst
		if wr == 0 {
			wr = sysRate
		}
		switch u.Int("commission_type") {
		case 1:
			wf = 0
		case 2:
			wf = 1
		}
		gr, gf := d.Int("referral_percentage"), d.Int("only_first_purchase")
		if gr == 0 {
			gr, gf = sysRate, sysFirst
		}
		rate.test(gr == min(max(wr, 0), 100) && gf == wf, id)
		c := d.Str("refer_code")
		code.test(c != "" && len([]rune(c)) <= 20 && codes[strings.ToLower(c)] == 1, id)
		ban.test(d.Int("enable") == 1-u.Int("banned"), id)
		adm.test(d.Int("is_admin") == u.Int("is_admin"), id)
	}
	s.done(mail, pw, refer, tg, rate, code, ban, adm)
	s.eq("余额合计", sum(src, col("balance")), sum(s.dst["user_wallet"].All(), col("balance")))
	s.eq("佣金合计", sum(src, col("commission_balance")), sum(s.dst["user_wallet"].All(), col("commission")))
	w := &each{name: "每个用户的钱包"}
	wallets := map[int64]v2b.Row{}
	for _, r := range s.dst["user_wallet"].All() {
		wallets[r.Int("user_id")] = r
	}
	for id, u := range s.users {
		r, ok := wallets[id]
		w.test(ok && r.Int("balance") == u.Int("balance") && r.Int("commission") == u.Int("commission_balance") && r.Int("gift_amount") == 0, id)
	}
	s.done(w)
}

func (s *state) checkSubscriptions() {
	have, cred, exp, forever, status, used, quota, limits, plan, resets, marker := &each{name: "谁有订阅"}, &each{name: "订阅 token 与 uuid"}, &each{name: "到期时间"},
		&each{name: "永久用户 ⇔ 1971 年之前"}, &each{name: "订阅状态"}, &each{name: "已用流量"}, &each{name: "流量额度（绝不为 0）"}, &each{name: "在期用户的设备数与限速"},
		&each{name: "订阅的套餐存在且对应"}, &each{name: "流量重置日与 v2board 相同"}, &each{name: "当天的重置已标记"}
	mark := s.at.In(s.loc).Format("2006-01-02") + " 00:00:00"
	bound := time.Date(1971, 1, 1, 0, 0, 0, 0, s.loc)
	for id, u := range s.users {
		d, ok := s.subs[id]
		have.test(ok == s.wantsSub(u), id)
		if !ok || !s.wantsSub(u) {
			continue
		}
		cred.test(d.Str("token") == u.Str("token") && d.Str("uuid") == u.Str("uuid") && d.ID() == id, id)
		end := s.parse(d.Str("expire_time"))
		forever.test(u.Null("expired_at") == end.Before(bound), id)
		if !u.Null("expired_at") {
			exp.test(end.Unix() == max(u.Int("expired_at"), 40000000), id)
		}
		in := s.term(u)
		wantStatus := int64(1)
		if !in {
			wantStatus = 3
		} else if u.Int("u")+u.Int("d") >= u.Int("transfer_enable") {
			wantStatus = 2
		}
		status.test(d.Int("status") == wantStatus && d.Null("finished_at") == (wantStatus == 1), id)
		used.test(d.Int("upload") == u.Int("u") && d.Int("download") == u.Int("d"), id)
		quota.test(d.Int("traffic") > 0 && d.Int("traffic") == max(u.Int("transfer_enable"), 1), id)
		p, ok := s.dstPlans[d.Int("subscribe_id")]
		if !ok {
			plan.test(false, id)
			continue
		}
		sp, known := s.plans[u.Int("plan_id")]
		plan.test(!known || p.Str("name") == sp.Str("name"), id)
		if !in {
			continue
		}
		limits.test(p.Int("device_limit") == u.Int("device_limit") && p.Int("speed_limit") == u.Int("speed_limit")*1048576, id)
		start := s.parse(d.Str("start_time"))
		resets.test(s.sameResets(u, sp, known, p, start), id)
		if p.Int("reset_cycle") != 0 {
			got := d.Str("traffic_reset_at")
			marker.test(len(got) >= 19 && got[:19] == mark && !start.After(s.at), id)
		}
	}
	s.done(have, cred, exp, forever, status, used, quota, limits, plan, resets, marker)
}

// sameResets walks the coming days and compares v2board's ResetTraffic command
// with PPanel's calendar.
func (s *state) sameResets(u, sp v2b.Row, known bool, p v2b.Row, start time.Time) bool {
	if u.Null("expired_at") || !known {
		return p.Int("reset_cycle") == 0 // v2board resets neither
	}
	method := s.site.Int("reset_traffic_method", 0)
	if !sp.Null("reset_traffic_method") {
		method = sp.Int("reset_traffic_method")
	}
	end := time.Unix(u.Int("expired_at"), 0).In(s.loc)
	start = start.In(s.loc)
	day := s.at.In(s.loc)
	for i := 1; i <= 800; i++ {
		d := time.Date(day.Year(), day.Month(), day.Day()+i, 12, 0, 0, 0, s.loc)
		if d.After(end) || method == 1 && d.After(end.AddDate(0, 0, -26)) {
			break // v2board does not reset in the last 25 days
		}
		last := time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, s.loc).Day()
		var want, got bool
		switch method {
		case 0:
			want = d.Day() == 1
		case 1:
			want = d.Day() == end.Day() || d.Day() == last && end.Day() >= last
		case 3:
			want = d.Month() == 1 && d.Day() == 1
		case 4:
			want = d.Month() == end.Month() && d.Day() == end.Day()
		}
		switch p.Int("reset_cycle") {
		case 1:
			got = d.Day() == 1
		case 2:
			got = d.Day() == min(start.Day(), last)
		case 3:
			got = d.Month() == start.Month() && d.Day() == min(start.Day(), last)
		}
		if want != got {
			// 29 February: PPanel moves it to the 28th in common years,
			// v2board skips the year.
			if method == 4 && end.Month() == 2 && end.Day() == 29 {
				continue
			}
			return false
		}
	}
	return true
}

type tier struct {
	Quantity int64       `json:"quantity"`
	Discount json.Number `json:"discount"`
}

// price is PPanel's: the lowest tier the quantity reaches, in exact decimals,
// rounded down.
func price(unit, q int64, tiers []tier) int64 {
	full := new(big.Rat).SetInt64(unit * q)
	best := big.NewRat(100, 1)
	for _, t := range tiers {
		f, err := strconv.ParseFloat(string(t.Discount), 64)
		if err != nil {
			return -1
		}
		d, _ := new(big.Rat).SetString(strconv.FormatFloat(f, 'f', -1, 64))
		if t.Quantity <= q && d.Cmp(best) < 0 {
			best = d
		}
	}
	x := full.Mul(full, best)
	x.Quo(x, big.NewRat(100, 1))
	return new(big.Int).Quo(x.Num(), x.Denom()).Int64()
}

var months = []struct {
	col string
	n   int64
}{{"month_price", 1}, {"quarter_price", 3}, {"half_year_price", 6}, {"year_price", 12}, {"two_year_price", 24}, {"three_year_price", 36}}

func (s *state) checkPlans() {
	s.eq("套餐数（不含专属）", len(s.plans), len(where(s.dst["subscribe"].All(), func(r v2b.Row) bool { return r.ID() < 20001 })))
	prices, offered, extra, shop, free, limit, group, stock, text := &each{name: "每个周期的价格（按 PPanel 的算法）"}, &each{name: "每个周期都有档位"}, &each{name: "没有多余的档位"},
		&each{name: "商店里出售的套餐"}, &each{name: "没有价格的套餐不出售"}, &each{name: "套餐流量与限速"}, &each{name: "套餐的权限组标签"}, &each{name: "套餐库存"}, &each{name: "套餐介绍里没有 JSON 残留"}
	active := map[int64]int64{}
	for _, u := range s.users {
		if s.term(u) {
			active[u.Int("plan_id")]++
		}
	}
	for id, p := range s.plans {
		d, ok := s.dstPlans[id]
		if !ok {
			prices.test(false, id)
			continue
		}
		var tiers []tier
		_ = json.Unmarshal([]byte(d.Str("discount")), &tiers)
		unit := map[string]int64{"Month": 1, "Year": 12}[d.Str("unit_time")]
		any := false
		n := 0
		for _, m := range months {
			if p.Null(m.col) {
				continue
			}
			any = true
			label := fmt.Sprintf("%d %s", id, m.col)
			if unit == 0 || m.n%unit != 0 {
				prices.test(false, label)
				continue
			}
			q := m.n / unit
			if !s.cfg.Accepted("plan-price", fmt.Sprint(id)) {
				prices.test(price(d.Int("unit_price"), q, tiers) == p.Int(m.col), label)
			}
			has := slices.ContainsFunc(tiers, func(t tier) bool { return t.Quantity == q })
			if q == 1 {
				has = d.Int("show_original_price") == 1
			} else {
				n++
			}
			offered.test(has, label)
		}
		extra.test(len(tiers) == n && (any || p.Null("onetime_price") || d.Str("unit_time") == "NoLimit"), id)
		if !any && !p.Null("onetime_price") {
			prices.test(d.Int("unit_price") == p.Int("onetime_price"), id)
		}
		sellable := any || !p.Null("onetime_price")
		free.test(sellable || d.Int("sell") == 0, id)
		// the signed-in shop lists every sell=1 plan of the default language
		shop.test((d.Str("language") == "" && d.Int("sell") == 1) == (sellable && p.Int("show") == 1 && p.Int("renew") == 1), id)
		limit.test(d.Int("traffic") == max(p.Int("transfer_enable")<<30, 1) && d.Int("speed_limit") == p.Int("speed_limit")<<20 && d.Int("device_limit") == p.Int("device_limit"), id)
		group.test(d.Str("node_tags") == fmt.Sprintf("g%d", p.Int("group_id")) && d.Str("nodes") == "", id)
		want := int64(-1)
		if !p.Null("capacity_limit") {
			want = max(0, p.Int("capacity_limit")-active[id])
		}
		if p.Int("show") == 0 && d.Int("sell") == 1 {
			want = 0
		}
		stock.test(d.Int("inventory") == want, id)
		text.test(!strings.HasPrefix(strings.TrimSpace(d.Str("description")), `[{"`), id)
	}
	s.done(prices, offered, extra, shop, free, limit, group, stock, text)
	s.checkPlanPolicies()
}

func (s *state) checkPlanPolicies() {
	reset, refund, hidden := &each{name: "没有免费的流量重置"}, &each{name: "没有自助退款"}, &each{name: "专属套餐不可见、不可新购"}
	for _, d := range s.dst["subscribe"].All() {
		reset.test(d.Int("replacement") > 0, d.ID())
		refund.test(d.Int("allow_deduction") == 0, d.ID())
		if d.ID() >= 20001 {
			hidden.test(d.Int("show") == 0 && d.Int("inventory") == 0 && d.Str("language") == "custom", d.ID())
		}
	}
	s.done(reset, refund, hidden)
}

type protocol struct {
	Type              string         `json:"type"`
	Port              int64          `json:"port"`
	Enable            bool           `json:"enable"`
	Security          string         `json:"security"`
	SNI               string         `json:"sni"`
	CertMode          string         `json:"cert_mode"`
	RealityPrivateKey string         `json:"reality_private_key"`
	RealityPublicKey  string         `json:"reality_public_key"`
	RealityShortID    string         `json:"reality_short_id"`
	Cipher            string         `json:"cipher"`
	ServerKey         string         `json:"server_key"`
	ObfsPassword      string         `json:"obfs_password"`
	Transport         string         `json:"transport"`
	Path              string         `json:"path"`
	Host              string         `json:"host"`
	ServiceName       string         `json:"service_name"`
	Flow              string         `json:"flow"`
	PluginOptions     map[string]any `json:"plugin_opts"`
	Ratio             float64        `json:"ratio"`
}

// dropCodes are the blockers whose acceptance leaves a node out.
var dropCodes = []string{"node-protocol", "node-transport", "node-encryption", "node-flow", "node-cipher", "node-obfs", "node-tls"}

func firstPort(s string) int64 {
	s, _, _ = strings.Cut(strings.ReplaceAll(s, " ", ""), ",")
	s, _, _ = strings.Cut(s, "-")
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func groups(s string) map[int64]bool {
	var l []any
	_ = json.Unmarshal([]byte(s), &l)
	out := map[int64]bool{}
	for _, x := range l {
		n, _ := strconv.ParseInt(fmt.Sprint(x), 10, 64)
		out[n] = true
	}
	return out
}

func jsonObj(s string) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

type node struct {
	key, label string
	groups     map[int64]bool
	show       bool
	row        v2b.Row
	typ        string
}

func (s *state) checkNodes() {
	servers := map[int64]v2b.Row{}
	for _, r := range s.dst["servers"].All() {
		servers[r.ID()] = r
	}

	// Nodes are recognised by what users see, not by id. Two that look the
	// same are told apart by their server's settings.
	dst := map[string][]v2b.Row{}
	label := func(name, host, typ string, port int64) string {
		return fmt.Sprintf("%s|%s|%d|%s", name, host, port, typ)
	}
	for _, r := range s.dst["nodes"].All() {
		l := label(r.Str("name"), r.Str("address"), r.Str("protocol"), r.Int("port"))
		dst[l] = append(dst[l], r)
	}
	settings := func(d v2b.Row) (protocol, bool) {
		sv, ok := servers[d.Int("server_id")]
		var l []protocol
		if !ok || json.Unmarshal([]byte(sv.Str("protocols")), &l) != nil || len(l) != 1 || l[0].Type != d.Str("protocol") || !l[0].Enable {
			return protocol{}, false
		}
		return l[0], true
	}
	taken := map[int64]bool{}
	var src []node
	present, fields, secrets, show, tls, ratio := &each{name: "每个节点都在（或已明确接受放弃）"}, &each{name: "节点的端口、传输与协议"}, &each{name: "节点密钥"}, &each{name: "节点显示状态"}, &each{name: "TLS 节点有 SNI 和 cert_mode（否则 PPanel 不下发）"}, &each{name: "节点倍率"}
	for _, typ := range v2b.NodeTables {
		for _, r := range s.src.T("v2_server_" + typ).All() {
			n := node{key: fmt.Sprintf("%s:%d", typ, r.ID()), row: r, typ: typ, groups: groups(r.Str("group_id")), show: r.Int("show") == 1,
				label: label(r.Str("name"), strings.TrimSpace(r.Str("host")), canonical(typ, r), firstPort(r.Str("port")))}
			var d v2b.Row
			for _, x := range dst[n.label] {
				p, ok := settings(x)
				if !taken[x.ID()] && (d.Len() == 0 || ok && s.sameProtocol(typ, r, p) && s.sameSecrets(typ, r, p)) {
					d = x
				}
			}
			if d.Len() == 0 {
				accepted := slices.ContainsFunc(dropCodes, func(c string) bool { return s.cfg.Accepted(c, n.key) })
				if r.Int("parent_id") > 0 {
					pk := fmt.Sprintf("%s:%d", typ, r.Int("parent_id"))
					accepted = accepted || slices.ContainsFunc(dropCodes, func(c string) bool { return s.cfg.Accepted(c, pk) })
				}
				present.test(accepted, n.key)
				continue
			}
			taken[d.ID()] = true
			src = append(src, n)
			present.test(true, n.key)
			show.test((d.Int("enabled") == 1) == n.show, n.key)
			p, ok := settings(d)
			if !ok {
				fields.test(false, n.key)
				continue
			}
			if r.Int("parent_id") > 0 {
				continue // shares its parent's server, compared there
			}
			fields.test(s.sameProtocol(n.typ, r, p), n.key)
			secrets.test(s.sameSecrets(n.typ, r, p), n.key)
			want, _ := strconv.ParseFloat(r.Str("rate"), 64)
			ratio.test(p.Ratio == want, n.key)
			tls.test(p.Security != "tls" || p.SNI != "" && p.CertMode != "", n.key)
		}
	}
	s.done(present, fields, secrets, show, tls, ratio)
	s.eq("节点总数", len(src), s.dst["nodes"].Len())
	s.checkVisibleNodes(src, dst)
}

func (s *state) checkVisibleNodes(src []node, dst map[string][]v2b.Row) {
	visible := &each{name: "每个在期用户看得到的节点集合"}
	for id, u := range s.users {
		d, ok := s.subs[id]
		if !ok || !s.term(u) {
			continue
		}
		want := []string{}
		for _, n := range src {
			if n.show && u.Int("group_id") > 0 && n.groups[u.Int("group_id")] {
				want = append(want, n.label)
			}
		}
		got := []string{}
		tag := s.dstPlans[d.Int("subscribe_id")]
		if tag.Len() > 0 && tag.Str("node_tags") != "" {
			for l, rows := range dst {
				for _, n := range rows {
					if n.Int("enabled") == 1 && slices.Contains(strings.Split(n.Str("tags"), ","), tag.Str("node_tags")) {
						got = append(got, l)
					}
				}
			}
		}
		sort.Strings(want)
		sort.Strings(got)
		visible.test(slices.Equal(want, got), id)
	}
	s.done(visible)
}

func canonical(typ string, r v2b.Row) string {
	if typ == "v2node" {
		typ = r.Str("protocol")
	}
	if typ == "hysteria2" {
		return "hysteria"
	}
	return typ
}

func (s *state) sameProtocol(typ string, r v2b.Row, p protocol) bool {
	t := canonical(typ, r)
	if p.Type != t || p.Port != r.Int("server_port") {
		return false
	}
	switch t {
	case "vless", "vmess", "trojan":
		network := r.Str("network")
		if network == "" {
			network = "tcp"
		}
		c := "network_settings"
		if typ == "vmess" {
			c = "networkSettings"
		}
		m := jsonObj(r.Str(c))
		str := func(k string) string { v, _ := m[k].(string); return v }
		path, host, svc := "", "", ""
		switch network {
		case "ws":
			path = str("path")
			h, _ := m["headers"].(map[string]any)
			host, _ = h["Host"].(string)
		case "httpupgrade", "xhttp":
			path, host = str("path"), str("host")
		case "grpc":
			svc = str("serviceName")
		}
		flow := r.Str("flow")
		if flow == "none" {
			flow = ""
		}
		return p.Transport == network && p.Path == path && p.Host == host && p.ServiceName == svc && p.Flow == flow
	case "shadowsocks":
		host := ""
		switch {
		case typ == "shadowsocks" && r.Str("obfs") == "http":
			host, _ = jsonObj(r.Str("obfs_settings"))["host"].(string)
		case typ == "v2node" && r.Str("network") == "http":
			host, _ = jsonObj(r.Str("network_settings"))["Host"].(string)
		}
		got, _ := p.PluginOptions["host"].(string)
		return p.Cipher == r.Str("cipher") && got == host
	}
	return true
}

func (s *state) sameSecrets(typ string, r v2b.Row, p protocol) bool {
	m := jsonObj(r.Str("tls_settings"))
	str := func(k string) string {
		if v, ok := m[k]; ok && v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	switch {
	case (typ == "vless" || typ == "v2node") && r.Int("tls") == 2:
		return p.Security == "reality" && p.RealityPrivateKey == str("private_key") && p.RealityPublicKey == str("public_key") && p.RealityShortID == str("short_id") && p.SNI == str("server_name")
	case p.Type == "shadowsocks":
		n := map[string]int{"2022-blake3-aes-128-gcm": 16, "2022-blake3-aes-256-gcm": 32}[r.Str("cipher")]
		h := md5.Sum([]byte(r.Str("created_at"))) //nolint:gosec // G401: compare the legacy Shadowsocks server key
		return p.ServerKey == hex.EncodeToString(h[:])[:n]
	case p.Type == "hysteria":
		want := ""
		if r.Str("obfs") == "salamander" {
			want = r.Str("obfs_password")
		}
		return p.ObfsPassword == want && p.Security == "tls"
	case p.Type == "trojan" || p.Type == "tuic" || p.Type == "anytls":
		return p.Security == "tls"
	}
	return (p.Security == "tls") == (r.Int("tls") == 1)
}

func (s *state) checkOrders() {
	src, dst := s.src.T("v2_order").All(), s.dst["order"].All()
	s.eq("订单数", len(src), len(dst))
	paid := func(r v2b.Row) bool { return r.Int("status") == 3 || r.Int("status") == 4 }
	s.eq("已完成订单金额合计（含手续费）", sum(where(src, paid), func(r v2b.Row) int64 { return r.Int("total_amount") + r.Int("handling_amount") }),
		sum(where(dst, func(r v2b.Row) bool { return r.Int("status") == 5 }), col("amount")))
	s.eq("已发佣金合计", sum(where(src, func(r v2b.Row) bool { return r.Int("commission_status") == 2 }), func(r v2b.Row) int64 {
		if !r.Null("actual_commission_balance") {
			return r.Int("actual_commission_balance")
		}
		return r.Int("commission_balance")
	}), sum(dst, col("commission")))
	by := map[int64]v2b.Row{}
	for _, r := range dst {
		by[r.ID()] = r
	}
	calls := map[string]int{}
	for _, r := range src {
		calls[r.Str("callback_no")]++
	}
	row, trade, open, parts := &each{name: "订单的用户、单号、类型与状态"}, &each{name: "唯一的回调号保留，重复的置空"}, &each{name: "没有未完结的订单"}, &each{name: "订单金额的组成"}
	for _, o := range src {
		d, ok := by[o.ID()]
		if !ok {
			row.test(false, o.ID())
			continue
		}
		typ := map[int64]int64{1: 1, 2: 2, 3: 1, 4: 3, 9: 4}[o.Int("type")]
		st := int64(3)
		if paid(o) {
			st = 5
		}
		row.test(d.Int("user_id") == o.Int("user_id") && d.Str("order_no") == o.Str("trade_no") && (typ == 0 || d.Int("type") == typ) && d.Int("status") == st, o.ID())
		want := ""
		if calls[o.Str("callback_no")] == 1 {
			want = o.Str("callback_no")
		}
		trade.test(d.Str("trade_no") == want && d.Null("trade_no") == (want == ""), o.ID())
		open.test(d.Int("status") == 3 || d.Int("status") == 5, o.ID())
		parts.test(d.Int("price") == o.Int("total_amount")+o.Int("discount_amount")+o.Int("surplus_amount")+o.Int("balance_amount") &&
			d.Int("price") == d.Int("amount")-d.Int("fee_amount")+d.Int("discount")+d.Int("gift_amount") && d.Int("gift_amount") == o.Int("balance_amount") && d.Int("fee_amount") == o.Int("handling_amount"), o.ID())
	}
	s.done(row, trade, open, parts)
	s.checkCoupons()
}

func (s *state) checkCoupons() {
	cp := &each{name: "优惠券（类型互换、次数、停用）"}
	coupons := map[int64]v2b.Row{}
	for _, r := range s.dst["coupon"].All() {
		coupons[r.ID()] = r
	}
	for _, r := range s.src.T("v2_coupon").All() {
		d, ok := coupons[r.ID()]
		left, unlimited := r.Int("limit_use"), r.Null("limit_use")
		period := strings.TrimSpace(r.Str("limit_period"))
		usable := r.Int("show") == 1 && (unlimited || left > 0) && (period == "" || period == "[]" || period == "null") && (r.Int("type") == 1 || r.Int("type") == 2)
		ok = ok && d.Str("code") == strings.TrimSpace(r.Str("code")) && d.Int("discount") == r.Int("value") &&
			d.Int("start_time") == r.Int("started_at")*1000 && d.Int("expire_time") == r.Int("ended_at")*1000
		if usable && ok {
			wantType := int64(1) // percent
			if r.Int("type") == 1 {
				wantType = 2
			}
			ok = d.Int("type") == wantType && (unlimited && d.Int("count") == 0 || !unlimited && d.Int("count") == left) && d.Int("user_limit") == r.Int("limit_use_with_user")
			l := groups(r.Str("limit_plan_ids"))
			got := map[int64]bool{}
			for _, x := range strings.Split(d.Str("subscribe"), ",") {
				if n, err := strconv.ParseInt(x, 10, 64); err == nil {
					got[n] = true
				}
			}
			ok = ok && (len(l) == 0) == (len(got) == 0)
			for id := range l {
				ok = ok && got[id]
			}
			for id := range got {
				p := s.dstPlans[id]
				named := p.Len() > 0 && slices.ContainsFunc(s.src.T("v2_plan").All(), func(x v2b.Row) bool { return l[x.ID()] && x.Str("name") == p.Str("name") })
				ok = ok && (l[id] || id >= 20001 && named)
			}
		}
		cp.test(ok && (usable || d.Int("enable") == 0), r.ID())
	}
	s.done(cp)
}

func (s *state) checkContent() {
	s.eq("工单数", s.src.T("v2_ticket").Len(), s.dst["ticket"].Len())
	known := map[int64]bool{}
	for _, r := range s.src.T("v2_ticket").All() {
		known[r.ID()] = true
	}
	s.eq("工单消息数", len(where(s.src.T("v2_ticket_message").All(), func(r v2b.Row) bool { return known[r.Int("ticket_id")] })),
		s.dst["ticket_follow"].Len()+len(where(s.dst["ticket"].All(), func(r v2b.Row) bool { return !r.Null("description") })))
	first := map[int64]v2b.Row{}
	for _, m := range s.src.T("v2_ticket_message").All() {
		t := m.Int("ticket_id")
		if f, ok := first[t]; !ok || m.ID() < f.ID() {
			first[t] = m
		}
	}
	tk := &each{name: "工单的首条消息、用户与状态"}
	dst := map[int64]v2b.Row{}
	for _, r := range s.dst["ticket"].All() {
		dst[r.ID()] = r
	}
	for _, r := range s.src.T("v2_ticket").All() {
		d, ok := dst[r.ID()]
		want := int64(2)
		if r.Int("status") == 1 {
			want = 4
		} else if r.Int("reply_status") == 0 {
			want = 1
		}
		msg := ""
		if m, ok := first[r.ID()]; ok {
			msg = m.Str("message")
		}
		tk.test(ok && d.Int("status") == want && d.Int("user_id") == r.Int("user_id") && d.Str("description") == msg, r.ID())
	}
	s.done(tk)
	s.eq("文档数", s.src.T("v2_knowledge").Len(), s.dst["document"].Len())
	doc, docs := &each{name: "文档里没有占位符"}, &each{name: "文档内容（无占位符的原样）"}
	src := map[int64]v2b.Row{}
	for _, r := range s.src.T("v2_knowledge").All() {
		src[r.ID()] = r
	}
	for _, d := range s.dst["document"].All() {
		if !s.cfg.Accepted("doc-placeholder", fmt.Sprint(d.ID())) {
			doc.test(!strings.Contains(d.Str("content"), "{{"), d.ID())
		}
		r, ok := src[d.ID()]
		docs.test(ok && d.Str("title") == r.Str("title") && d.Int("show") == r.Int("show") && (strings.Contains(r.Str("body"), "{{") || d.Str("content") == r.Str("body")), d.ID())
	}
	s.done(doc, docs)
	s.eq("公告数", s.src.T("v2_notice").Len(), s.dst["announcement"].Len())
}

func (s *state) setting(cat, key string) string {
	for _, r := range s.dst["system"].All() {
		if r.Str("category") == cat && r.Str("key") == key {
			return r.Str("value")
		}
	}
	return "(没有这项设置)"
}

func (s *state) checkSettings() {
	s.eq("订阅路径", s.site.SubscribePath(), s.setting("subscribe", "SubscribePath"))
	s.eq("站点名称", s.site.Str("app_name", "V2Board"), s.setting("site", "SiteName"))
	s.eq("返佣比例", s.site.Int("invite_commission", 10), s.setting("invite", "ReferralPercentage"))
	s.eq("货币", s.site.Str("currency", "CNY"), s.setting("currency", "CurrencyUnit"))
	secret := s.setting("server", "NodeSecret")
	s.eq("NodeSecret 已生成且不是 v2board 的 token", true, len(secret) >= 16 && secret != s.site.Str("server_token", ""))
	pay, tokens := &each{name: "支付：EPay 齐全、停用、域名完整"}, &each{name: "支付回调 token 稳定且唯一"}
	dst, seen := map[int64]v2b.Row{}, map[string]int{}
	for _, r := range s.dst["payment"].All() {
		dst[r.ID()] = r
		seen[strings.ToLower(r.Str("token"))]++
	}
	for _, r := range s.src.T("v2_payment").All() {
		if r.Str("payment") != "EPay" {
			_, ok := dst[r.ID()]
			pay.test(!ok, r.ID())
			continue
		}
		d, ok := dst[r.ID()]
		pay.test(ok && d.Int("enable") == 0 && strings.HasPrefix(d.Str("domain"), "http") && jsonObj(d.Str("config"))["key"] == jsonObj(r.Str("config"))["key"], r.ID())
		tokens.test(ok && d.Str("token") == PaymentToken(r.ID(), r.Str("uuid")) && seen[strings.ToLower(d.Str("token"))] == 1, r.ID())
	}
	s.done(pay, tokens)
	var mail map[string]any
	enabled := false
	for _, r := range s.dst["auth_method"].All() {
		if r.Str("method") == "email" {
			mail, enabled = jsonObj(r.Str("config")), r.Int("enabled") == 1
		}
	}
	blank := &each{name: "邮件模板与标题不为空"}
	for _, k := range []string{"verify_email", "expiration_email", "traffic_exceed_email", "maintenance_email"} {
		for _, x := range []string{"_template", "_subject"} {
			v, _ := mail[k+x].(string)
			blank.test(strings.TrimSpace(v) != "", k+x)
		}
	}
	s.done(blank)
	host := ""
	if p, ok := mail["platform_config"].(map[string]any); ok {
		host, _ = p["host"].(string)
	}
	s.eq("邮件服务器", s.site.Str("email_host", ""), host)
	s.eq("邮件登录方式启用", true, enabled)
}
