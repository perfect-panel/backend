package convert

import (
	"time"
)

// expiredMark is written for expired_at 0: expired long ago, but after 1971,
// because PPanel reads anything earlier as "no limit".
const expiredMark = 40000000

// Expire is the subscription's end as a Unix time; 0 stands for no limit.
func Expire(null bool, at int64) int64 {
	if null {
		return 0
	}
	return max(at, expiredMark)
}

// Anchor is the start_time that makes PPanel reset on the days v2board does:
// the latest date before now with the same day of the month as expire (or of
// the year, for yearly cycles).
func Anchor(method int64, expire, now time.Time, loc *time.Location) (time.Time, bool) {
	e := expire.In(loc)
	at := func(y int, m time.Month) (time.Time, bool) {
		t := time.Date(y, m, e.Day(), e.Hour(), e.Minute(), e.Second(), 0, loc)
		return t, t.Day() == e.Day() && !t.After(now)
	}
	switch method {
	case 1:
		n := now.In(loc)
		for i := range 13 {
			first := time.Date(n.Year(), n.Month()-time.Month(i), 1, 0, 0, 0, 0, loc)
			if t, ok := at(first.Year(), first.Month()); ok {
				return t, true
			}
		}
	case 3: // New Year's Day
		return time.Date(now.In(loc).Year(), 1, 1, 0, 0, 0, 0, loc), true
	case 4:
		for i := range 9 {
			if t, ok := at(now.In(loc).Year()-i, e.Month()); ok && t.Month() == e.Month() {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func (c *converter) convertSubscriptions() {
	t := c.table("user_subscribe", "id", "user_id", "order_id", "subscribe_id", "start_time", "expire_time", "finished_at", "traffic", "download", "upload", "token", "uuid", "status", "note", "created_at", "updated_at", "traffic_reset_at")
	type last struct{ order, at int64 }
	lasts := map[int64]last{}
	for _, o := range c.d.T("v2_order").All() {
		if s := o.Int("status"); s != 3 && s != 4 {
			continue
		}
		if k := o.Int("type"); k < 1 || k > 3 {
			continue
		}
		l := lasts[o.Int("user_id")]
		lasts[o.Int("user_id")] = last{o.ID(), max(l.at, o.Int("created_at"))}
	}
	now := c.now.Unix()
	for _, u := range c.d.T("v2_user").All() {
		uid := u.ID()
		pid, ok := c.plan[uid]
		if !ok {
			continue
		}
		null, at, in := u.Null("expired_at"), u.Int("expired_at"), c.inTerm(u)
		p, hasPlan := c.plans[u.Int("plan_id")]
		l := lasts[uid]
		start := l.at
		if start == 0 {
			start = u.Int("created_at")
		}
		start = min(start, now)
		var resetAt any
		if hasPlan && in {
			m := c.resetMethod(p)
			if !null {
				if a, ok := Anchor(m, time.Unix(at, 0), c.now, c.loc); ok {
					start = a.Unix()
				}
			}
			if ResetCycle(m) != 0 {
				resetAt = c.day(c.now) // today's reset is done: v2board did it
			}
		}
		end := Expire(null, at)
		used, quota := u.Int("u")+u.Int("d"), u.Int("transfer_enable")
		status := 1
		var finished any
		switch {
		case !in:
			status, finished = 3, c.time(end)
		case used >= quota:
			status, finished = 2, c.time(now)
		}
		if quota <= 0 {
			c.warn("user-zero-traffic", id(uid), "用户流量额度为 0：在 PPanel 里 0 表示不限，因此写成 1 字节")
		}
		t.add(uid, uid, l.order, pid, c.time(start), c.time(end), finished, max(quota, 1), u.Int("d"), u.Int("u"),
			u.Str("token"), u.Str("uuid"), status, "", c.time(u.Int("created_at")), c.time(u.Int("updated_at")), resetAt)
	}
}
