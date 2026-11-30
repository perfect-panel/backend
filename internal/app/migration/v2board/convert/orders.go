package convert

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
)

func (c *converter) quantity(plan int64, period string) int64 {
	if pr := c.pricing[plan]; pr != nil {
		if q := pr.Quantity[period]; q > 0 {
			return q
		}
	}
	for _, x := range Periods {
		if x.Col == period {
			return x.Months
		}
	}
	return 1
}

func (c *converter) convertOrders() {
	t := c.table("order", "id", "parent_id", "user_id", "order_no", "type", "quantity", "price", "amount", "gift_amount", "discount", "coupon", "commission", "commission_referer_id",
		"payment_id", "method", "fee_amount", "trade_no", "status", "subscribe_id", "user_subscribe_id", "is_new", "created_at", "updated_at")
	payments, coupons := map[int64]string{}, map[int64]string{}
	for _, p := range c.d.T("v2_payment").All() {
		payments[p.ID()] = p.Str("payment")
	}
	for _, p := range c.d.T("v2_coupon").All() {
		coupons[p.ID()] = p.Str("code")
	}
	callbacks, numbers, firstNew := map[string]int{}, map[string]bool{}, map[int64]int64{}
	for _, o := range c.d.T("v2_order").All() {
		callbacks[o.Str("callback_no")]++
		if s, k := o.Int("status"), o.Int("type"); (s == 3 || s == 4) && k >= 1 && k <= 3 && firstNew[o.Int("user_id")] == 0 {
			firstNew[o.Int("user_id")] = o.ID()
		}
	}
	refunds := int64(0)
	for _, o := range c.d.T("v2_order").All() {
		oid, uid := o.ID(), o.Int("user_id")
		if k := fold(o.Str("trade_no")); numbers[k] || k == "" {
			c.block("order-no-duplicate", id(oid), "订单号为空或重复")
		} else {
			numbers[k] = true
		}
		typ, ok := map[int64]int{1: 1, 2: 2, 3: 1, 4: 3, 9: 4}[o.Int("type")]
		if !ok {
			c.ask("order-type", id(oid), "认不出的订单类型；接受后按新购导入")
			typ = 1
		}
		status := 3
		switch o.Int("status") {
		case 0:
			c.warn("order-pending", id(oid), "待支付订单：导入为已关闭；之后到达的付款回调不会入账，请在切换前处理")
		case 1:
			c.ask("order-processing", id(oid), "已付款、开通中的订单：先让 v2board 处理完队列；接受后导入为已关闭（钱已收、服务没开）")
		case 2:
		case 3, 4:
			status = 5
		default:
			c.ask("order-status", id(oid), "认不出的订单状态；接受后导入为已关闭")
		}
		if _, ok := c.users[uid]; !ok {
			c.warn("order-user-missing", id(oid), "订单的用户已不存在，原样导入")
		}
		if o.Int("refund_amount") != 0 {
			refunds++
		}
		callback := o.Str("callback_no")
		method := ""
		switch {
		case slices.Contains(c.cfg.Orders.ManualMarks, callback):
			method = "manual"
		case slices.ContainsFunc(c.cfg.Orders.CommissionPrefixes, func(p string) bool { return p != "" && strings.HasPrefix(callback, p) }):
			method = "commission"
		case o.Int("payment_id") == 0:
			method = "balance"
		case payments[o.Int("payment_id")] != "":
			method = payments[o.Int("payment_id")]
		default:
			method = "unknown"
		}
		// PPanel keeps trade_no unique; shared notes such as
		// manual_operation cannot stay.
		var trade any
		if callback != "" {
			if callbacks[callback] == 1 {
				trade = callback
			} else {
				c.count(Info, "order-callback-shared", "回调号（callback_no）为空以外的重复值：订单的 trade_no 置空", 1)
			}
		}
		fee, discount, gift := o.Int("handling_amount"), o.Int("discount_amount")+o.Int("surplus_amount"), o.Int("balance_amount")
		commission, referer := int64(0), int64(0)
		if o.Int("commission_status") == 2 {
			commission = o.Int("commission_balance")
			if !o.Null("actual_commission_balance") {
				commission = o.Int("actual_commission_balance")
			}
			referer = o.Int("invite_user_id")
		}
		sub := int64(0)
		if _, ok := c.plan[uid]; ok && status == 5 {
			sub = uid
		}
		coupon := any(nil)
		if status == 5 { // PPanel counts these against the per-user limit
			coupon = orNull(coupons[o.Int("coupon_id")])
		}
		t.add(oid, int64(0), uid, o.Str("trade_no"), typ, c.quantity(o.Int("plan_id"), o.Str("period")),
			o.Int("total_amount")+discount+gift, o.Int("total_amount")+fee, gift, discount, coupon, commission, referer,
			int64(-1), method, fee, trade, status, o.Int("plan_id"), sub, flag(status == 5 && firstNew[uid] == oid),
			c.time(o.Int("created_at")), c.time(o.Int("updated_at")))
	}
	c.count(Warn, "order-refund", "有退款金额的订单：PPanel 没有对应的列，退款额不导入", refunds)
}

func (c *converter) convertCoupons() {
	t := c.table("coupon", "id", "name", "code", "count", "type", "discount", "start_time", "expire_time", "user_limit", "subscribe", "used_count", "enable", "created_at", "updated_at")
	seen := map[string]bool{}
	for _, r := range c.d.T("v2_coupon").All() {
		cid, code := r.ID(), strings.TrimSpace(r.Str("code"))
		if k := fold(code); seen[k] || k == "" {
			c.block("coupon-duplicate", id(cid), "优惠码为空或重复（忽略大小写）")
		} else {
			seen[k] = true
		}
		enable := r.Int("show") == 1
		// v2board: 1 amount, 2 percent. PPanel: 1 percent, 2 amount.
		typ := map[int64]int{1: 2, 2: 1}[r.Int("type")]
		if typ == 0 {
			c.ask("coupon-type", id(cid), "认不出的优惠券类型；接受后以停用状态导入")
			typ, enable = 2, false
		}
		left := r.Int("limit_use") // uses left; NULL is unlimited, which is 0 in PPanel
		if !r.Null("limit_use") && left <= 0 {
			left, enable = 1, false
		}
		plans, err := csvInts(r.Str("limit_plan_ids"))
		if err != nil {
			c.ask("coupon-plans", id(cid), "优惠券的套餐限制读不懂；接受后以停用状态导入")
			enable = false
		}
		for _, p := range slices.Clone(plans) {
			for d, src := range c.out.Dedicated {
				if src == p {
					plans = append(plans, d)
				}
			}
		}
		slices.Sort(plans)
		if len(plans) == 0 && err == nil && strings.TrimSpace(r.Str("limit_plan_ids")) == "[]" {
			plans = nil // v2board reads an empty list as no limit
		}
		list := joinInts(plans)
		if len(list) > 255 {
			c.ask("coupon-plans-long", id(cid), "优惠券限定的套餐太多，PPanel 存不下；接受后以停用状态导入")
			list, enable = "", false
		}
		if p := strings.TrimSpace(r.Str("limit_period")); p != "" && p != "[]" && p != "null" {
			c.warn("coupon-period", id(cid), "优惠券限定购买周期，PPanel 没有这个功能：以停用状态导入")
			enable = false
		}
		t.add(cid, r.Str("name"), code, max(left, 0), typ, r.Int("value"), r.Int("started_at")*1000, r.Int("ended_at")*1000, max(r.Int("limit_use_with_user"), 0), list, int64(0), flag(enable),
			c.time(r.Int("created_at")), c.time(r.Int("updated_at")))
	}
}

func csvInts(s string) ([]int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return nil, nil
	}
	var l []any
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		return nil, err
	}
	var out []int64
	for _, x := range l {
		n, err := strconv.ParseInt(fmt.Sprint(x), 10, 64)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func joinInts(l []int64) string {
	s := make([]string, len(l))
	for i, n := range l {
		s[i] = id(n)
	}
	return strings.Join(s, ",")
}

func (c *converter) convertTickets() {
	t := c.table("ticket", "id", "title", "description", "user_id", "status", "created_at", "updated_at")
	f := c.table("ticket_follow", "ticket_id", "from", "type", "content", "created_at")
	byTicket := map[int64][]v2b.Row{}
	for _, m := range c.d.T("v2_ticket_message").All() {
		byTicket[m.Int("ticket_id")] = append(byTicket[m.Int("ticket_id")], m)
	}
	known := map[int64]bool{}
	for _, r := range c.d.T("v2_ticket").All() {
		tid := r.ID()
		known[tid] = true
		l := byTicket[tid]
		sort.SliceStable(l, func(i, j int) bool { return l[i].ID() < l[j].ID() })
		status := 2 // answered
		switch {
		case r.Int("status") == 1:
			status = 4
		case r.Int("reply_status") == 0:
			status = 1
		}
		var desc any
		if len(l) > 0 {
			desc = l[0].Str("message")
		}
		t.add(tid, r.Str("subject"), desc, r.Int("user_id"), status, c.time(r.Int("created_at")), c.time(r.Int("updated_at")))
		for i, m := range l {
			if i == 0 {
				continue
			}
			from := "System"
			if m.Int("user_id") == r.Int("user_id") {
				from = "User"
			}
			f.add(tid, from, 1, m.Str("message"), c.time(m.Int("created_at")))
		}
	}
	lost := int64(0)
	for tid, l := range byTicket {
		if !known[tid] {
			lost += int64(len(l))
		}
	}
	c.count(Warn, "ticket-message-orphan", "工单已删除但留下的消息，不导入", lost)
}

// decodeTags undoes JSON escapes in a tag list, so that Chinese tags match.
func decodeTags(s string) string {
	var l []any
	if json.Unmarshal([]byte(s), &l) != nil {
		return s
	}
	return fmt.Sprint(l...)
}
