package convert

import (
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
)

const (
	gib  = 1 << 30
	mbps = 1 << 20 // PPanel stores speed limits in 1048576 bit/s

	firstDedicated = 20001
)

// Periods are v2board's price columns with their length in months.
var Periods = []struct {
	Col    string
	Months int64
}{{"month_price", 1}, {"quarter_price", 3}, {"half_year_price", 6}, {"year_price", 12}, {"two_year_price", 24}, {"three_year_price", 36}}

// Tier is a quantity discount. Discount is a decimal so that it is stored
// exactly as computed.
type Tier struct {
	Quantity int64       `json:"quantity"`
	Discount json.Number `json:"discount"`
}

// Pricing is how a v2board plan's prices read in PPanel.
type Pricing struct {
	Unit         string
	UnitPrice    int64
	Tiers        []Tier
	ShowOriginal bool
	None         bool             // no price at all: must not be sold
	Quantity     map[string]int64 // price column -> quantity
}

// Price is PPanel's price of quantity units: the best tier the quantity
// reaches applies, not the tier of exactly that quantity.
func Price(unit, quantity int64, tiers []Tier) int64 {
	price := unit * quantity
	best := big.NewRat(100, 1)
	for _, t := range tiers {
		d, ok := new(big.Rat).SetString(string(t.Discount))
		if ok && t.Quantity > 0 && quantity >= t.Quantity && d.Sign() >= 0 && d.Cmp(best) < 0 {
			best = d
		}
	}
	if best.Cmp(big.NewRat(100, 1)) == 0 || price <= 0 {
		return price
	}
	x := new(big.Rat).Mul(big.NewRat(price, 100), best)
	return new(big.Int).Quo(x.Num(), x.Denom()).Int64()
}

// percent is the smallest percentage, in the fewest decimals from 6 on, that
// still gives price out of full.
func percent(price, full int64) json.Number {
	if price >= full || full <= 0 {
		return "100"
	}
	for dec := 6; ; dec++ {
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dec+2)), nil)
		n := new(big.Int).Mul(big.NewInt(price), scale)
		n.Add(n, big.NewInt(full-1)).Quo(n, big.NewInt(full)) // ceil
		s := new(big.Rat).SetFrac(n, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dec)), nil)).FloatString(dec)
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		// PPanel parses the tier as a float64 and takes its shortest form.
		f, _ := strconv.ParseFloat(s, 64)
		if dec >= 12 || Price(full, 1, []Tier{{1, json.Number(strconv.FormatFloat(f, 'f', -1, 64))}}) == price {
			return json.Number(s)
		}
	}
}

// NewPricing maps the plan's prices. problems are the periods PPanel would
// charge differently, as "column 12000 -> 11900".
func NewPricing(p v2b.Row) (pr *Pricing, problems []string, dropsOnetime, syntheticUnit bool) {
	type offer struct {
		col           string
		months, price int64
	}
	var offers []offer
	for _, x := range Periods {
		if !p.Null(x.Col) {
			offers = append(offers, offer{x.Col, x.Months, p.Int(x.Col)})
		}
	}
	pr = &Pricing{Unit: "Month", ShowOriginal: true, Quantity: map[string]int64{}}
	if len(offers) == 0 {
		if p.Null("onetime_price") {
			pr.None = true
			return pr, nil, false, false
		}
		pr.Unit, pr.UnitPrice = "NoLimit", p.Int("onetime_price")
		pr.Quantity["onetime_price"] = 1
		return pr, nil, false, false
	}
	div := int64(12)
	for _, o := range offers {
		if o.months%12 != 0 {
			div = 1
		}
	}
	if div == 12 {
		pr.Unit = "Year"
	}
	base := false
	for _, o := range offers {
		q := o.months / div
		pr.Quantity[o.col] = q
		if q == 1 {
			base, pr.UnitPrice = true, o.price
		}
	}
	if !base { // the smallest unit price every period fits under
		pr.ShowOriginal = false
		for _, o := range offers {
			q := o.months / div
			pr.UnitPrice = max(pr.UnitPrice, (o.price+q-1)/q)
		}
	}
	for _, o := range offers {
		if q := o.months / div; q > 1 {
			pr.Tiers = append(pr.Tiers, Tier{q, percent(o.price, pr.UnitPrice*q)})
		}
	}
	for _, o := range offers {
		if got := Price(pr.UnitPrice, o.months/div, pr.Tiers); got != o.price {
			problems = append(problems, fmt.Sprintf("%s %d→%d", o.col, o.price, got))
		}
	}
	return pr, problems, !p.Null("onetime_price"), !base
}

// resetMethod is the plan's v2board reset method; NULL follows the site.
func (c *converter) resetMethod(p v2b.Row) int64 {
	if p.Null("reset_traffic_method") {
		return c.site.Int("reset_traffic_method", 0)
	}
	return p.Int("reset_traffic_method")
}

// ResetCycle is PPanel's reset_cycle of a v2board reset method.
func ResetCycle(method int64) int64 {
	switch method {
	case 0:
		return 1
	case 1:
		return 2
	case 3, 4:
		return 3
	}
	return 0
}

// dedicated identifies a hidden plan: what its holders have that their plan
// does not.
type dedicated struct {
	plan, device, speed, group, traffic int64 // traffic only for plan 0
	noReset                             bool
}

func (c *converter) addPlan(t *Table, pid int64, p v2b.Row, name, language string, show, sell bool, inventory, traffic, speed, device, group, sort, cycle int64, pr *Pricing, created, updated string) {
	tiers := pr.Tiers
	if tiers == nil {
		tiers = []Tier{}
	}
	discount, _ := json.Marshal(tiers)
	// Never 0: PPanel's API would sell the reset for nothing.
	reset := c.cfg.Plans.ResetPriceFallback
	desc := ""
	if p.Len() > 0 {
		desc = Markdown(p.Str("content"))
		switch {
		case p.Int("reset_price") > 0:
			reset = p.Int("reset_price")
		case pr.UnitPrice > 0:
			reset = pr.UnitPrice
		}
	}
	tag := ""
	if group > 0 {
		tag = "g" + id(group)
	}
	t.add(pid, name, language, desc, pr.UnitPrice, pr.Unit, string(discount), reset, inventory, max(traffic, 1), speed*mbps, device, 0,
		flag(show), flag(sell), sort, 0, 0, cycle, 1, flag(pr.ShowOriginal), "", tag, created, updated)
}

func (c *converter) convertPlans() {
	t := c.table("subscribe", "id", "name", "language", "description", "unit_price", "unit_time", "discount", "replacement", "inventory", "traffic", "speed_limit", "device_limit", "quota",
		"show", "sell", "sort", "deduction_ratio", "allow_deduction", "reset_cycle", "renewal_reset", "show_original_price", "nodes", "node_tags", "created_at", "updated_at")
	active := map[int64]int64{}
	for _, u := range c.d.T("v2_user").All() {
		if c.inTerm(u) && u.Int("plan_id") > 0 {
			active[u.Int("plan_id")]++
		}
	}

	for _, p := range c.d.T("v2_plan").All() {
		pid := p.ID()
		pr, problems, dropsOnetime, synthetic := NewPricing(p)
		c.pricing[pid] = pr
		if pid >= firstDedicated {
			c.block("plan-id-high", id(pid), "套餐 id ≥ 20001，与专属套餐的编号冲突")
		}
		if len(problems) > 0 {
			c.ask("plan-price", id(pid), "PPanel 的单价×数量×折扣表达不出这个套餐的价格（例如更长的周期反而单价更高）；接受后按 PPanel 的价格卖")
		}
		if dropsOnetime {
			c.ask("plan-onetime-dropped", id(pid), "套餐同时有周期价和一次性价；PPanel 只能有一种，一次性价不导入")
		}
		if synthetic {
			c.ask("plan-no-unit-price", id(pid), "套餐没有月价（或年价）：单价只能推算，界面不显示，但 API 能按推算单价买 1 个单位")
		}
		sell, show := p.Int("renew") == 1, p.Int("show") == 1
		if pr.None {
			if sell || show {
				c.warn("plan-no-price", id(pid), "套餐没有任何价格：PPanel 会当成免费卖，因此导入为不可售")
			}
			sell = false
		}
		if show && !sell && !pr.None {
			c.ask("plan-show-no-renew", id(pid), "套餐可新购但不可续费（show=1, renew=0）；PPanel 没有对应，接受后导入为不可售")
		}
		language := ""
		inventory := int64(-1)
		if !p.Null("capacity_limit") {
			inventory = max(p.Int("capacity_limit")-active[pid], 0)
			c.warn("plan-capacity", id(pid), "有名额限制：PPanel 的库存只减不增，用户到期不会自动释放名额")
		}
		if !show && sell { // renewable for its holders only
			language, inventory = "custom", 0
		}
		if p.Int("transfer_enable") <= 0 {
			c.warn("plan-zero-traffic", id(pid), "套餐流量为 0：在 PPanel 里 0 表示不限，因此写成 1 字节")
		}
		if !c.groups[p.Int("group_id")] {
			c.warn("plan-group-missing", id(pid), "套餐的权限组不存在，看不到任何节点")
		}
		if runes(p.Str("name")) > 255 {
			c.block("plan-name-long", id(pid), "套餐名超过 255 个字符")
		}
		cycle := ResetCycle(c.resetMethod(p))
		if pr.Unit == "NoLimit" {
			cycle = 0 // v2board never resets users without an expiry
		}
		if m := c.resetMethod(p); m < 0 || m > 4 {
			c.block("plan-reset-method", id(pid), "认不出的流量重置方式")
		}
		c.addPlan(t, pid, p, p.Str("name"), language, show, sell, inventory, p.Int("transfer_enable")*gib, p.Int("speed_limit"), p.Int("device_limit"), p.Int("group_id"),
			p.Int("sort"), cycle, pr, c.time(p.Int("created_at")), c.time(p.Int("updated_at")))
	}
	c.addDedicatedPlans(t)
}

func (c *converter) addDedicatedPlans(t *Table) {
	keys, orphans := c.assignPlans()
	for i, k := range keys {
		pid := int64(firstDedicated + i)
		c.out.Dedicated[pid] = k.plan
		p, ok := c.plans[k.plan]
		if !ok {
			c.addPlan(t, pid, v2b.Row{}, c.cfg.Plans.OrphanName, "custom", false, false, 0, k.traffic, k.speed, k.device, k.group, 2000, 0, &Pricing{Unit: "Month", ShowOriginal: true}, c.time(c.now.Unix()), c.time(c.now.Unix()))
			continue
		}
		pr := c.pricing[k.plan]
		cycle := ResetCycle(c.resetMethod(p))
		if pr.Unit == "NoLimit" || k.noReset {
			cycle = 0
		}
		c.addPlan(t, pid, p, p.Str("name"), "custom", false, p.Int("renew") == 1 && !pr.None, 0, p.Int("transfer_enable")*gib, k.speed, k.device, k.group,
			p.Int("sort")+1000, cycle, pr, c.time(p.Int("created_at")), c.time(p.Int("updated_at")))
	}
	c.count(Info, "plan-dedicated", "需要新建的专属隐藏套餐数（用户的设备数/限速/分组与套餐不同，或永久用户不应按月重置）", int64(len(keys)))
	if orphans > 0 && c.cfg.Plans.OrphanName == "" {
		c.block("orphan-name", "", "有在期用户没有套餐（或套餐已删除）：请在配置 plans.orphan_name 给他们的专属套餐起名")
	}
}

// assignPlans gives every user with service a PPanel plan and returns the
// dedicated ones in id order.
func (c *converter) assignPlans() (keys []dedicated, orphans int) {
	need, users := map[dedicated][]int64{}, int64(0)
	for _, u := range c.d.T("v2_user").All() {
		uid, pid := u.ID(), u.Int("plan_id")
		p, ok := c.plans[pid]
		in := c.inTerm(u)
		if !ok {
			if in && u.Int("group_id") > 0 && u.Int("transfer_enable") > 0 {
				c.warn("user-no-plan", id(uid), "在期用户没有套餐或套餐已删除：放进专属隐藏套餐，不可续费")
				k := dedicated{device: u.Int("device_limit"), speed: u.Int("speed_limit"), group: u.Int("group_id"), traffic: u.Int("transfer_enable")}
				need[k] = append(need[k], uid)
				orphans++
			} else if pid > 0 {
				c.warn("user-plan-deleted", id(uid), "已到期用户的套餐已删除：不建订阅（旧订阅链接失效）")
			}
			continue
		}
		c.plan[uid] = pid
		if !in {
			continue
		}
		k := dedicated{plan: pid, device: u.Int("device_limit"), speed: u.Int("speed_limit"), group: u.Int("group_id")}
		k.noReset = u.Null("expired_at") && c.pricing[pid].Unit != "NoLimit" && ResetCycle(c.resetMethod(p)) != 0
		if k.noReset || k.device != p.Int("device_limit") || k.speed != p.Int("speed_limit") || k.group != p.Int("group_id") {
			need[k] = append(need[k], uid)
			users++
		}
		if u.Null("expired_at") && c.pricing[pid].Unit != "NoLimit" {
			c.warn("user-forever-periodic", id(uid), "永久用户挂在周期套餐上：续费后在 PPanel 会变成有期限")
		}
	}
	for k := range need {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		for _, x := range [][2]int64{{a.plan, b.plan}, {a.device, b.device}, {a.speed, b.speed}, {a.group, b.group}, {a.traffic, b.traffic}} {
			if x[0] != x[1] {
				return x[0] < x[1]
			}
		}
		return !a.noReset && b.noReset
	})
	for i, k := range keys {
		for _, uid := range need[k] {
			c.plan[uid] = int64(firstDedicated + i)
		}
	}
	c.count(Info, "user-dedicated", "用专属隐藏套餐的在期用户数", users+int64(orphans))
	return keys, orphans
}

// Markdown turns v2board's JSON feature list into a Markdown list. Other
// content passes through.
func Markdown(content string) string {
	var l []struct {
		Feature string `json:"feature"`
		Support any    `json:"support"`
	}
	if json.Unmarshal([]byte(content), &l) != nil || l == nil {
		return content
	}
	var b strings.Builder
	for i, f := range l {
		if i > 0 {
			b.WriteByte('\n')
		}
		s := strings.ReplaceAll(strings.ReplaceAll(f.Feature, "\r", ""), "\n", " ")
		switch f.Support {
		case true, "true", "1", float64(1):
		default:
			s = "~~" + s + "~~"
		}
		b.WriteString("- " + s)
	}
	return b.String()
}
