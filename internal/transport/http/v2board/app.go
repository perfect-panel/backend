package v2board

// The app half: the v2board user API that v2board clients call, as PPanel API
// calls. The app's auth_data is the PPanel session token.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	account "github.com/perfect-panel/backend/internal/module/identity/entity/user"

	billingdto "github.com/perfect-panel/backend/internal/module/billing/contract"
)

type M = map[string]any

// Settings are the v2board options clients read.
type Settings struct {
	Guest      M        `json:"guest"`
	Comm       M        `json:"comm"`
	AppURL     string   `json:"app_url"`
	SubURL     string   `json:"subscribe_url"`
	InviteRate int64    `json:"invite_rate"`
	GmailLimit bool     `json:"gmail_limit"`
	Suffixes   []string `json:"email_suffix"`
}

type server struct {
	drafts       draftStore
	billing      LegacyBilling
	authenticate func(context.Context, string) (context.Context, error)
	upstream     string
	cfg          Settings
	client       *http.Client
	loc          *time.Location
	now          func() time.Time
}

type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string      { return e.msg }
func abort(code int, msg string) error { return &apiError{code, msg} }

const msgLogin = "未登录或登陆已过期"

// request is an app call with its input, which clients send as a query, a
// form or JSON.
type request struct {
	*http.Request
	in    map[string]string
	token string
}

func (r *request) num(k string) int64 { n, _ := strconv.ParseInt(r.in[k], 10, 64); return n }

func parseInput(r *http.Request) (map[string]string, error) {
	in := map[string]string{}
	fill := func(v url.Values) {
		for k, s := range v {
			in[k] = s[len(s)-1]
		}
	}
	fill(r.URL.Query())
	if r.Method != http.MethodPost {
		return in, nil
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
		if err := r.ParseMultipartForm(1 << 20); err != nil { //nolint:gosec // G120: MaxBytesReader above also limits non-file fields
			return nil, err
		}
		fill(r.PostForm)
		return in, nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if s := bytes.TrimSpace(b); len(s) > 0 && s[0] == '{' {
		d := json.NewDecoder(bytes.NewReader(s))
		d.UseNumber()
		var m M
		if err := d.Decode(&m); err != nil {
			return nil, err
		}
		for k, v := range m {
			if v != nil {
				in[k] = fmt.Sprint(v)
			}
		}
		return in, nil
	}
	v, err := url.ParseQuery(string(b))
	fill(v)
	return in, err
}

// --- PPanel ----------------------------------------------------------------

type plan struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	UnitPrice   int64  `json:"unit_price"`
	UnitTime    string `json:"unit_time"`
	Discount    []struct {
		Quantity int64   `json:"quantity"`
		Discount float64 `json:"discount"`
	} `json:"discount"`
	Replacement int64    `json:"replacement"`
	Inventory   int64    `json:"inventory"`
	Traffic     int64    `json:"traffic"`
	Speed       int64    `json:"speed_limit"`
	Devices     int64    `json:"device_limit"`
	NodeTags    []string `json:"node_tags"`
	Show        bool     `json:"show"`
	Sell        bool     `json:"sell"`
	ShowUnit    bool     `json:"show_original_price"` // sold in single units too
	Sort        int64    `json:"sort"`
	ResetCycle  int64    `json:"reset_cycle"`
	CreatedAt   int64    `json:"created_at"`
	UpdatedAt   int64    `json:"updated_at"`
}

func (p *plan) oneTime() bool { return p.UnitTime == "NoLimit" }

// months is the length of the plan's unit: the migration uses years for
// plans that are only sold by the year.
func (p *plan) months() int64 {
	if p.UnitTime == "Year" {
		return 12
	}
	return 1
}

type subscription struct {
	ID       int64  `json:"id"`
	PlanID   int64  `json:"subscribe_id"`
	Plan     plan   `json:"subscribe"`
	Start    int64  `json:"start_time"`
	Expire   int64  `json:"expire_time"`
	Traffic  int64  `json:"traffic"`
	Download int64  `json:"download"`
	Upload   int64  `json:"upload"`
	Token    string `json:"token"`
	Status   int    `json:"status"` // 1 active, 2 traffic used up, 3 expired
}

// forever: PPanel marks a subscription without an end with a time before 1971.
func (s *subscription) forever() bool { return s.Expire < 31536000000 }

type order struct {
	OrderNo   string `json:"order_no"`
	Type      int    `json:"type"` // 1 purchase, 2 renewal, 3 reset, 4 recharge
	Quantity  int64  `json:"quantity"`
	Price     int64  `json:"price"`
	Amount    int64  `json:"amount"`
	Gift      int64  `json:"gift_amount"`
	Discount  int64  `json:"discount"`
	CouponOff int64  `json:"coupon_discount"`
	Fee       int64  `json:"fee_amount"`
	Payment   struct {
		ID int64 `json:"id"`
	} `json:"payment"`
	TradeNo   string `json:"trade_no"`
	Status    int    `json:"status"`
	PlanID    int64  `json:"subscribe_id"`
	Plan      plan   `json:"subscribe"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// status maps PPanel's order status to v2board's.
func (o *order) status() int {
	switch o.Status {
	case 1:
		return 0
	case 2:
		return 1
	case 5:
		return 3
	}
	return 2
}

type profile struct {
	Balance    int64  `json:"balance"`
	Commission int64  `json:"commission"`
	Percent    int64  `json:"referral_percentage"`
	ReferCode  string `json:"refer_code"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
	Auth       []struct {
		Type string `json:"auth_type"`
		ID   string `json:"auth_identifier"`
	} `json:"auth_methods"`
}

func (p *profile) email() string {
	for _, a := range p.Auth {
		if a.Type == "email" {
			return a.ID
		}
	}
	return ""
}

func (p *profile) telegram() any {
	for _, a := range p.Auth {
		if a.Type == "telegram" {
			if n, err := strconv.ParseInt(a.ID, 10, 64); err == nil {
				return n
			}
		}
	}
	return nil
}

type upstreamError struct {
	code int
	msg  string
}

func (e *upstreamError) Error() string { return fmt.Sprintf("ppanel %d %s", e.code, e.msg) }

func (s *server) call(ctx context.Context, r *request, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	q, err := http.NewRequestWithContext(ctx, method, s.upstream+path, rd)
	if err != nil {
		return err
	}
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("User-Agent", r.UserAgent())

	if r.token != "" {
		q.Header.Set("Authorization", r.token)
	}
	for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "X-Forwarded-Proto"} {
		if v := r.Header.Get(h); v != "" {
			q.Header.Set(h, v)
		}
	}
	res, err := s.client.Do(q)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&env); err != nil {
		return fmt.Errorf("%s: status %d: %w", path, res.StatusCode, err)
	}
	if env.Code != 200 {
		return &upstreamError{env.Code, env.Msg}
	}
	if out == nil || len(env.Data) == 0 {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

var messages = map[int]string{
	401: "请求过于频繁，请稍后再试", 20001: "邮箱已在系统中存在", 90011: "邮箱已在系统中存在", 20002: "邮箱或密码错误",
	20003: "邮箱或密码错误", 20005: "余额不足", 20006: "本站已关闭注册", 20009: "邀请码无效", 70001: "邮箱验证码有误",
	90015: "今日验证码发送次数已达上限", 50001: "优惠券无效", 50002: "优惠券已无可用次数", 50003: "该订阅无法使用此优惠码",
	50004: "优惠券已无可用次数", 50005: "优惠券已过期", 50006: "优惠券无效", 60002: "该订阅无法续费，请更换其它订阅",
	60007: "当前商品已售罄", 61001: "订单不存在", 61002: "支付方式不可用", 61003: "订单不存在或已支付",
}

// asV2 is err as v2board would have answered it.
func asV2(err error, loggedIn bool) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	var ue *upstreamError
	if errors.As(err, &ue) {
		if loggedIn && ((ue.code >= 40002 && ue.code <= 40005) || ue.code == 20002 || ue.code == 20004) {
			return &apiError{403, msgLogin}
		}
		if ue.code == 20004 {
			return &apiError{500, "该账户已被停止使用"}
		}
		if m, ok := messages[ue.code]; ok {
			return &apiError{500, m}
		}
	}
	return &apiError{500, "请求失败，请稍后再试"}
}

func (s *server) profile(ctx context.Context, r *request) (*profile, error) {
	var p profile
	return &p, s.call(ctx, r, "GET", "/v1/public/user/info", nil, &p)
}

func (s *server) subscriptions(ctx context.Context, r *request) ([]subscription, error) {
	var l struct{ List []subscription }
	err := s.call(ctx, r, "GET", "/v1/public/user/subscribe", nil, &l)
	return l.List, err
}

// plans are the plans on display, in the panel's order.
func (s *server) plans(ctx context.Context, r *request) ([]plan, error) {
	var l struct{ List []plan }
	err := s.call(ctx, r, "GET", "/v1/public/subscribe/list", nil, &l)
	l.List = slices.DeleteFunc(l.List, func(p plan) bool { return !p.Show })
	slices.SortStableFunc(l.List, func(a, b plan) int { return int(a.Sort - b.Sort) })
	return l.List, err
}

func (s *server) orders(ctx context.Context, r *request, size int) ([]order, error) {
	var l struct{ List []order }
	err := s.call(ctx, r, "GET", "/v1/public/order/list?page=1&size="+strconv.Itoa(size), nil, &l)
	slices.SortStableFunc(l.List, func(a, b order) int { return int(b.CreatedAt - a.CreatedAt) })
	return l.List, err
}

// primary is the one subscription the app shows: usable ones first, then the
// newest.
func primary(l []subscription) *subscription {
	var best *subscription
	for i := range l {
		a := &l[i]
		if best == nil || rank(a) < rank(best) || (rank(a) == rank(best) && a.Start > best.Start) {
			best = a
		}
	}
	return best
}

func rank(s *subscription) int {
	switch s.Status {
	case 1:
		return 0
	case 2:
		return 1
	}
	return 2
}

// samePlan: a user's dedicated plan is the hidden copy of the plan it was
// made from, with the same name and price.
func samePlan(a, b *plan) bool {
	return a.ID == b.ID || (a.Name == b.Name && a.UnitPrice == b.UnitPrice && a.UnitTime == b.UnitTime)
}

// shown is the plan id the app sees for p: the plan on display it equals, or p.
func shown(p *plan, l []plan) int64 {
	if o := onDisplay(p, l); o != nil {
		return o.ID
	}
	return p.ID
}

func onDisplay(p *plan, l []plan) *plan {
	for i := range l {
		if samePlan(p, &l[i]) {
			return &l[i]
		}
	}
	return nil
}

// as is p's own limits under the identity of the plan on display.
func (p *plan) as(l []plan) M {
	o := onDisplay(p, l)
	if o == nil {
		return p.v2(p.ID)
	}
	q := *p
	q.Show, q.Sort, q.Discount, q.Description = o.Show, o.Sort, o.Discount, o.Description
	return q.v2(o.ID)
}

// --- v2board shapes --------------------------------------------------------

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func orNil(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func (p *plan) price(quantity int64) (int64, bool) {
	if quantity == 1 {
		return p.UnitPrice, true
	}
	for _, d := range p.Discount {
		if d.Quantity == quantity {
			return int64(float64(p.UnitPrice*quantity)*d.Discount/100 + 1e-6), true
		}
	}
	return 0, false
}

// quantity is how many units a term of months is; one unit is only on offer
// when the plan shows its unit price.
func (p *plan) quantity(months int64) (int64, bool) {
	q := months / p.months()
	return q, months%p.months() == 0 && q > 0 && (q > 1 || p.ShowUnit)
}

func (p *plan) v2(id int64) M {
	tier := func(months int64) any {
		if q, ok := p.quantity(months); ok && !p.oneTime() {
			if n, ok := p.price(q); ok && n > 0 {
				return n
			}
		}
		return nil
	}
	m := M{"id": id, "group_id": 0, "transfer_enable": p.Traffic >> 30, "device_limit": orNil(p.Devices), "name": p.Name,
		"speed_limit": orNil(p.Speed >> 20), "show": flag(p.Show), "sort": p.Sort, "renew": flag(p.Sell), "content": content(p.Description),
		"month_price": tier(1), "quarter_price": tier(3), "half_year_price": tier(6), "year_price": tier(12),
		"two_year_price": tier(24), "three_year_price": tier(36), "onetime_price": nil, "reset_price": orNil(p.Replacement),
		"reset_traffic_method": resetMethod(p.ResetCycle), "capacity_limit": nil, "created_at": p.CreatedAt / 1000, "updated_at": p.UpdatedAt / 1000}
	if p.oneTime() {
		m["onetime_price"] = p.UnitPrice
	}
	if p.oneTime() || p.UnitPrice == 0 { // v2board sold no reset for these
		m["reset_price"] = nil
	}
	if p.Inventory >= 0 {
		m["capacity_limit"] = p.Inventory
	}
	if len(p.NodeTags) > 0 {
		if g, err := strconv.Atoi(strings.TrimPrefix(p.NodeTags[0], "g")); err == nil {
			m["group_id"] = g
		}
	}
	return m
}

func resetMethod(c int64) int {
	switch c {
	case 1:
		return 0
	case 2:
		return 1
	case 3:
		return 4
	}
	return 2
}

// content rebuilds v2board's feature list from the Markdown list the
// migration made of it; other text passes through.
func content(md string) string {
	type feature struct {
		Feature string `json:"feature"`
		Support bool   `json:"support"`
	}
	var l []feature
	for _, line := range strings.Split(strings.TrimSpace(md), "\n") {
		t, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok {
			return md
		}
		off := len(t) > 4 && strings.HasPrefix(t, "~~") && strings.HasSuffix(t, "~~")
		if off {
			t = t[2 : len(t)-2]
		}
		l = append(l, feature{t, !off})
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(l); err != nil {
		return md
	}
	return strings.TrimSpace(b.String())
}

// resetDay is v2board's count of days to the next monthly reset.
func (s *server) resetDay(sub *subscription) any {
	if sub.forever() || sub.Expire <= s.now().UnixMilli() {
		return nil
	}
	now := s.now().In(s.loc)
	last := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, s.loc).Day()
	switch sub.Plan.ResetCycle {
	case 1:
		return last - now.Day()
	case 2:
		day := time.UnixMilli(sub.Start).In(s.loc).Day()
		switch {
		case day >= now.Day() && day >= last:
			return last - now.Day()
		case day >= now.Day():
			return day - now.Day()
		}
		return last - now.Day() + day
	}
	return nil
}

func period(p *plan, typ int, quantity int64) string {
	switch {
	case typ == 3:
		return "reset_price"
	case typ == 4:
		return "deposit"
	case p.oneTime():
		return "onetime_price"
	}
	switch quantity * p.months() {
	case 3:
		return "quarter_price"
	case 6:
		return "half_year_price"
	case 12:
		return "year_price"
	case 24:
		return "two_year_price"
	case 36:
		return "three_year_price"
	}
	return "month_price"
}

func (o *order) v2(list []plan) M {
	m := M{"invite_user_id": nil, "plan_id": int64(0), "coupon_id": nil, "payment_id": orNil(max(o.Payment.ID, 0)),
		"type": map[int]int{1: 1, 2: 2, 3: 4, 4: 9}[o.Type], "period": period(&o.Plan, o.Type, o.Quantity),
		"trade_no": o.OrderNo, "callback_no": nil, "total_amount": o.Amount - o.Fee, "handling_amount": orNil(o.Fee),
		"discount_amount": orNil(o.Discount + o.CouponOff), "surplus_amount": nil, "refund_amount": nil, "balance_amount": orNil(o.Gift),
		"surplus_order_ids": nil, "status": o.status(), "commission_status": 0, "commission_balance": 0, "actual_commission_balance": nil,
		"paid_at": nil, "created_at": o.CreatedAt / 1000, "updated_at": o.UpdatedAt / 1000}
	if s := o.status(); s == 1 || s == 3 {
		m["paid_at"] = o.UpdatedAt / 1000
	}
	if o.Type != 4 {
		m["plan_id"] = shown(&o.Plan, list)
		if o.Plan.ID > 0 {
			m["plan"] = o.Plan.as(list)
		} else {
			m["plan_id"] = o.PlanID
		}
	}
	return m
}

func depositPlan(m M) {
	m["plan"], m["bounus"], m["get_amount"] = M{"id": 0, "name": "deposit"}, 0, m["total_amount"]
}

// --- pending orders --------------------------------------------------------

// draft is an order the app created but has not chosen a payment for. PPanel
// needs the payment to create an order, so until then the draft is its
// trade_no and nothing else.
type draft struct {
	Nonce    string
	At       int64 // unix seconds
	Kind     byte  // p purchase, n renewal, r reset, d recharge
	Plan     int64 // PPanel plan; the amount of a recharge
	Sub      int64 // subscription to renew or reset
	Quantity int64
	Coupon   string
}

func (d *draft) String() string {
	b := func(n int64) string { return strconv.FormatInt(n, 36) }
	fields := []string{"D" + string(d.Kind), b(d.At), b(d.Plan), b(d.Sub), b(d.Quantity), hex.EncodeToString([]byte(d.Coupon))}
	if d.Nonce != "" {
		fields = append(fields, d.Nonce)
	}
	return strings.Join(fields, "_")
}

func parseDraft(t string) (*draft, bool) {
	f := strings.Split(t, "_")
	if (len(f) != 6 && len(f) != 7) || len(f[0]) != 2 || f[0][0] != 'D' || !strings.Contains("pnrd", f[0][1:]) {
		return nil, false
	}
	d := draft{Kind: f[0][1]}
	if len(f) == 7 {
		if b, err := hex.DecodeString(f[6]); err != nil || len(b) != 16 {
			return nil, false
		}
		d.Nonce = f[6]
	}
	for i, p := range []*int64{&d.At, &d.Plan, &d.Sub, &d.Quantity} {
		n, err := strconv.ParseInt(f[i+1], 36, 64)
		if err != nil || n < 0 {
			return nil, false
		}
		*p = n
	}
	c, err := hex.DecodeString(f[5])
	d.Coupon = string(c)
	return &d, err == nil
}

const draftLife = 2 * 3600 // v2board cancels an unpaid order after two hours

func (d *draft) typ() int { return map[byte]int{'p': 1, 'n': 2, 'r': 3, 'd': 4}[d.Kind] }

func (d *draft) key(ctx context.Context) (string, error) {
	buyer, ok := account.FromContext(ctx)
	if !ok || buyer.Id <= 0 {
		return "", abort(403, msgLogin)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("v2board/draft/%d/%s", buyer.Id, d.String())))
	return hex.EncodeToString(sum[:]), nil
}

func (s *server) create(ctx context.Context, d *draft, payment int64) (M, error) {
	kinds := map[byte]string{'p': "purchase", 'n': "renewal", 'r': "reset_traffic", 'd': "recharge"}
	req := billingdto.V2CreateOrderRequest{Type: kinds[d.Kind], PaymentID: payment, ReturnURL: s.cfg.AppURL}
	switch d.Kind {
	case 'p':
		req.SubscribeID, req.Quantity, req.Coupon = d.Plan, d.Quantity, d.Coupon
	case 'n':
		req.UserSubscribeID, req.Quantity, req.Coupon = d.Sub, d.Quantity, d.Coupon
	case 'r':
		req.UserSubscribeID = d.Sub
	case 'd':
		req.Amount = d.Plan
	}
	// Scope the idempotency key by buyer. Retrying the same draft
	// and payment method must never issue a second wallet debit.
	key, err := d.key(ctx)
	if err != nil {
		return nil, err
	}
	result, err := s.billing.LegacyCheckout(ctx, &req, key)
	if err != nil {
		return nil, err
	}
	if result.Payment != nil {
		return paymentResult(result.Payment.Type, result.Payment.CheckoutURL)
	}
	if result.Order.PaymentStatus == "paid" {
		return M{"type": -1, "data": true}, nil
	}
	return nil, abort(500, "订单不存在或已支付")
}

// quote prices the draft before a payment is chosen.
func (s *server) quote(ctx context.Context, r *request, d *draft) (price, total int64, p *plan, err error) {
	if d.Kind == 'd' {
		return d.Plan, d.Plan, nil, nil
	}
	subs, err := s.subscriptions(ctx, r)
	if err != nil {
		return 0, 0, nil, err
	}
	for i := range subs {
		if subs[i].ID == d.Sub {
			p = &subs[i].Plan
		}
	}
	if p == nil {
		l, err := s.plans(ctx, r)
		if err != nil {
			return 0, 0, nil, err
		}
		for i := range l {
			if l[i].ID == d.Plan {
				p = &l[i]
			}
		}
	}
	if p == nil {
		return 0, 0, nil, abort(500, "订阅计划不存在")
	}
	if d.Kind == 'r' {
		return p.Replacement, p.Replacement, p, nil
	}
	var q struct{ Price, Amount int64 }
	body := M{"subscribe_id": d.Plan, "quantity": d.Quantity, "coupon": d.Coupon}
	if d.Kind == 'n' {
		body["user_subscribe_id"] = d.Sub
	}
	err = s.call(ctx, r, "POST", "/v1/public/order/pre", body, &q)
	return q.Price, q.Amount, p, err
}

func (s *server) paidByBalance(ctx context.Context, r *request, d *draft, total int64) (bool, error) {
	if d.Kind == 'd' {
		return false, nil
	}
	p, err := s.profile(ctx, r)
	return err == nil && p.Balance >= total, err
}

// --- handlers --------------------------------------------------------------

type handler func(context.Context, *request) (M, error)
type route struct {
	method string
	auth   bool
	fn     handler
}

func (s *server) routes() map[string]route {
	return map[string]route{
		"guest/comm/config":             {"GET", false, s.guestConfig},
		"passport/auth/login":           {"POST", false, s.login},
		"passport/auth/register":        {"POST", false, s.register},
		"passport/auth/forget":          {"POST", false, s.forget},
		"passport/comm/sendEmailVerify": {"POST", false, s.sendEmailVerify},
		"passport/comm/pv":              {"POST", false, pageView},
		"user/comm/config":              {"GET", true, s.commConfig},
		"user/info":                     {"GET", true, s.info},
		"user/checkLogin":               {"GET", true, s.checkLogin},
		"user/getSubscribe":             {"GET", true, s.getSubscribe},
		"user/changePassword":           {"POST", true, s.changePassword},
		"user/resetSecurity":            {"GET", true, s.resetSecurity},
		"user/plan/fetch":               {"GET", true, s.planFetch},
		"user/notice/fetch":             {"GET", true, s.noticeFetch},
		"user/invite/fetch":             {"GET", true, s.inviteFetch},
		"user/invite/save":              {"GET", true, inviteSave},
		"user/stat/getTrafficLog":       {"GET", true, trafficLog},
		"user/coupon/check":             {"POST", true, s.couponCheck},
		"user/order/save":               {"POST", true, s.orderSave},
		"user/order/checkout":           {"POST", true, s.orderCheckout},
		"user/order/check":              {"GET", true, s.orderCheck},
		"user/order/detail":             {"GET", true, s.orderDetail},
		"user/order/fetch":              {"GET", true, s.orderFetch},
		"user/order/cancel":             {"POST", true, s.orderCancel},
		"user/order/getPaymentMethod":   {"GET", true, s.paymentMethods},
	}
}

// @Summary Get public legacy site settings
// @Description Returns the migrated site settings, including registration, email verification, branding and terms.
// @Tags v2board
// @Produce json
// @Success 200 {object} v2board.DataResponse{data=v2board.GuestConfig}
// @Router /api/v1/guest/comm/config [get]
func (s *server) guestConfig(context.Context, *request) (M, error) {
	return M{"data": s.cfg.Guest}, nil
}

// @Summary Acknowledge a legacy page view
// @Description Compatibility response; always returns data=true for a valid request.
// @Tags v2board
// @Produce json
// @Success 200 {object} v2board.DataResponse{data=boolean}
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Router /api/v1/passport/comm/pv [post]
func pageView(context.Context, *request) (M, error) { return M{"data": true}, nil }

// @Summary Get legacy account site settings
// @Description Returns migrated settings for Telegram, withdrawals, currency and commissions.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=v2board.UserSiteConfig}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Router /api/v1/user/comm/config [get]
func (s *server) commConfig(context.Context, *request) (M, error) { return M{"data": s.cfg.Comm}, nil }

// @Summary Request an additional invite code
// @Description Additional invite codes cannot be created by this adapter. An authenticated request always receives the legacy limit error.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Additional invite code limit reached"
// @Router /api/v1/user/invite/save [get]
func inviteSave(context.Context, *request) (M, error) {
	return nil, abort(500, "已达到创建数量上限")
}

// @Summary Get the legacy traffic log placeholder
// @Description Returns data=[] for compatibility. Per-period traffic entries are unavailable from this endpoint.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=[]object}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Router /api/v1/user/stat/getTrafficLog [get]
func trafficLog(context.Context, *request) (M, error) { return M{"data": []any{}}, nil }

func credentials(r *request) (string, string, error) {
	email, pw := strings.TrimSpace(r.in["email"]), r.in["password"]
	switch {
	case !strings.Contains(email, "@"):
		return "", "", abort(422, "邮箱格式不正确")
	case pw == "":
		return "", "", abort(422, "密码不能为空")
	}
	return email, pw, nil
}

func (s *server) allowed(email string) error {
	email = strings.ToLower(email)
	if len(s.cfg.Suffixes) > 0 && !slices.ContainsFunc(s.cfg.Suffixes, func(x string) bool { return strings.HasSuffix(email, "@"+strings.ToLower(x)) }) {
		return abort(500, "邮箱后缀不处于白名单中")
	}
	if name, _, _ := strings.Cut(email, "@"); s.cfg.GmailLimit && strings.ContainsAny(name, ".+") {
		return abort(500, "不支持 Gmail 别名邮箱")
	}
	return nil
}

func (s *server) signIn(ctx context.Context, r *request, path string, body M) (M, error) {
	var t struct{ Token string }
	if err := s.call(ctx, r, "POST", path, body, &t); err != nil {
		return nil, err
	}
	r.token = t.Token
	subs, err := s.subscriptions(ctx, r)
	if err != nil {
		return nil, err
	}
	token := ""
	if p := primary(subs); p != nil {
		token = p.Token
	}
	return M{"data": M{"token": token, "is_admin": 0, "auth_data": t.Token}}, nil
}

// @Summary Sign in with a legacy client
// @Description Use data.auth_data for authenticated requests. data.token is the primary subscription token and may be empty.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Param email formData string true "Email address"
// @Param password formData string true "Account password"
// @Success 200 {object} v2board.DataResponse{data=v2board.SessionData}
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/passport/auth/login [post]
func (s *server) login(ctx context.Context, r *request) (M, error) {
	email, pw, err := credentials(r)
	if err != nil {
		return nil, err
	}
	return s.signIn(ctx, r, "/v1/auth/login", M{"email": email, "password": pw})
}

// @Summary Register a legacy client account
// @Description Returns the same session and subscription credentials as login. Invitation and verification requirements depend on the site settings.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Param email formData string true "Email address"
// @Param password formData string true "Account password"
// @Param invite_code formData string false "Invitation code"
// @Param email_code formData string false "Email verification code"
// @Success 200 {object} v2board.DataResponse{data=v2board.SessionData}
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/passport/auth/register [post]
func (s *server) register(ctx context.Context, r *request) (M, error) {
	email, pw, err := credentials(r)
	if err == nil {
		err = s.allowed(email)
	}
	if err != nil {
		return nil, err
	}
	body := M{"email": email, "password": pw, "invite": r.in["invite_code"], "code": r.in["email_code"]}
	m, err := s.signIn(ctx, r, "/v1/auth/register", body)
	var ue *upstreamError
	if errors.As(err, &ue) && ue.code == 20009 && body["invite"] != "" {
		// v2board ignores an unknown code unless invitations are required.
		body["invite"] = ""
		return s.signIn(ctx, r, "/v1/auth/register", body)
	}
	return m, err
}

// @Summary Send an email verification code
// @Description Requests a registration code by default or a password reset code when isforget is 1 or true.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Param email formData string true "Email address"
// @Param isforget formData string false "Set to 1 or true for a password reset"
// @Success 200 {object} v2board.DataResponse{data=boolean}
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/passport/comm/sendEmailVerify [post]
func (s *server) sendEmailVerify(ctx context.Context, r *request) (M, error) {
	email := strings.TrimSpace(r.in["email"])
	if !strings.Contains(email, "@") {
		return nil, abort(422, "邮箱格式不正确")
	}
	if err := s.allowed(email); err != nil {
		return nil, err
	}
	kind := 1 // registration
	if r.in["isforget"] == "1" || r.in["isforget"] == "true" {
		kind = 2
	}
	return M{"data": true}, s.call(ctx, r, "POST", "/v1/common/send_code", M{"email": email, "type": kind}, nil)
}

// @Summary Reset a forgotten password
// @Description Reset the account password using the email verification flow.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Param email formData string true "Account email address"
// @Param password formData string true "New password"
// @Param email_code formData string false "Password reset verification code, as required by the site"
// @Success 200 {object} v2board.DataResponse{data=boolean}
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/passport/auth/forget [post]
func (s *server) forget(ctx context.Context, r *request) (M, error) {
	email, pw, err := credentials(r)
	if err != nil {
		return nil, err
	}
	return M{"data": true}, s.call(ctx, r, "POST", "/v1/auth/reset", M{"email": email, "password": pw, "code": r.in["email_code"]}, nil)
}

// @Summary Change the account password
// @Description Requires the current password and the new password.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param old_password formData string true "Current password"
// @Param new_password formData string true "New password"
// @Success 200 {object} v2board.DataResponse{data=boolean}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/changePassword [post]
func (s *server) changePassword(ctx context.Context, r *request) (M, error) {
	err := s.call(ctx, r, "PUT", "/v1/public/user/password", M{"old_password": r.in["old_password"], "password": r.in["new_password"]}, nil)
	var ue *upstreamError
	if errors.As(err, &ue) && (ue.code == 20003 || ue.code == 400) {
		return nil, abort(500, "旧密码有误")
	}
	return M{"data": true}, err
}

// @Summary Check the legacy login session
// @Description Returns data.is_login=true for a valid session. An invalid session returns HTTP 403.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=v2board.LoginState}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/checkLogin [get]
func (s *server) checkLogin(ctx context.Context, r *request) (M, error) {
	_, err := s.profile(ctx, r)
	return M{"data": M{"is_login": true}}, err
}

// @Summary Get the legacy account profile
// @Description Includes wallet amounts in minor currency units and the primary subscription's traffic limit in bytes. Timestamps are Unix seconds.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=v2board.AccountInfo}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/info [get]
func (s *server) info(ctx context.Context, r *request) (M, error) {
	p, err := s.profile(ctx, r)
	if err != nil {
		return nil, err
	}
	sub, p2, err := s.current(ctx, r)
	if err != nil {
		return nil, err
	}
	m := M{"email": p.email(), "transfer_enable": 0, "device_limit": nil, "last_login_at": p.UpdatedAt / 1000, "created_at": p.CreatedAt / 1000,
		"banned": 0, "auto_renewal": 0, "remind_expire": 1, "remind_traffic": 1, "expired_at": 0, "balance": p.Balance,
		"commission_balance": p.Commission, "plan_id": nil, "discount": nil, "commission_rate": orNil(p.Percent), "telegram_id": p.telegram(),
		"uuid": "", "avatar_url": s.cfg.Guest["logo"]}
	if sub != nil {
		m["transfer_enable"], m["device_limit"], m["plan_id"], m["expired_at"] = sub.Traffic, orNil(sub.Plan.Devices), p2["id"], expiry(sub)
	}
	return M{"data": m}, nil
}

func expiry(s *subscription) any {
	if s.forever() {
		return nil
	}
	return s.Expire / 1000
}

// current is the user's primary subscription and its plan as the app sees it.
func (s *server) current(ctx context.Context, r *request) (*subscription, M, error) {
	subs, err := s.subscriptions(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	sub := primary(subs)
	if sub == nil {
		return nil, nil, nil
	}
	l, err := s.plans(ctx, r)
	return sub, sub.Plan.as(l), err
}

// @Summary Get the primary legacy subscription
// @Description Includes the subscription token, URL and usage counters u and d in bytes. With no subscription, the token is empty and the plan is omitted.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=v2board.SubscriptionInfo}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/getSubscribe [get]
func (s *server) getSubscribe(ctx context.Context, r *request) (M, error) {
	p, err := s.profile(ctx, r)
	if err != nil {
		return nil, err
	}
	sub, p2, err := s.current(ctx, r)
	if err != nil {
		return nil, err
	}
	m := M{"plan_id": nil, "token": "", "expired_at": 0, "u": 0, "d": 0, "transfer_enable": 0, "device_limit": nil, "email": p.email(),
		"uuid": "", "alive_ip": 0, "subscribe_url": s.cfg.SubURL, "reset_day": nil, "allow_new_period": "0"}
	if sub != nil {
		m["plan_id"], m["plan"], m["token"], m["expired_at"] = p2["id"], p2, sub.Token, expiry(sub)
		m["u"], m["d"], m["transfer_enable"], m["device_limit"] = sub.Upload, sub.Download, sub.Traffic, orNil(sub.Plan.Devices)
		m["subscribe_url"], m["reset_day"] = s.cfg.SubURL+url.QueryEscape(sub.Token), s.resetDay(sub)
	}
	return M{"data": m}, nil
}

// @Summary Rotate the primary subscription token
// @Description Changes the token and returns the replacement subscription URL. Calling this GET invalidates the previous subscription credential.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=string}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 404 {object} v2board.ErrorResponse "Resource no longer available"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/resetSecurity [get]
func (s *server) resetSecurity(ctx context.Context, r *request) (M, error) {
	sub, _, err := s.current(ctx, r)
	if err != nil {
		return nil, err
	}
	if sub == nil {
		return nil, abort(500, "订阅计划不存在")
	}
	if err := s.call(ctx, r, "PUT", "/v1/public/user/subscribe_token", M{"user_subscribe_id": sub.ID}, nil); err != nil {
		return nil, err
	}
	subscriptions, err := s.subscriptions(ctx, r)
	if err != nil {
		return nil, err
	}
	for _, updated := range subscriptions {
		if updated.ID == sub.ID {
			return M{"data": s.cfg.SubURL + url.QueryEscape(updated.Token)}, nil
		}
	}
	return nil, abort(404, "订阅已不存在")

}

// @Summary List legacy plans or get one plan
// @Description Without id, data is an array of plans. With a positive id, data is one plan object. Plans use the same fields as getSubscribe.data.plan. Plan capacity is expressed in GiB.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param id query integer false "Displayed legacy plan ID"
// @Success 200 {object} v2board.DataResponse
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/plan/fetch [get]
func (s *server) planFetch(ctx context.Context, r *request) (M, error) {
	l, err := s.plans(ctx, r)
	if err != nil {
		return nil, err
	}
	sub, p2, err := s.current(ctx, r)
	if err != nil {
		return nil, err
	}
	if want := r.num("id"); want > 0 {
		if sub != nil && p2["id"] == want {
			return M{"data": p2}, nil
		}
		for i := range l {
			if l[i].ID == want {
				return M{"data": l[i].v2(want)}, nil
			}
		}
		return nil, abort(500, "订阅计划不存在")
	}
	out := []M{}
	for i := range l {
		out = append(out, l[i].v2(l[i].ID))
	}
	return M{"data": out}, nil
}

// @Summary List notices or get one notice
// @Description Without id, data is a page of notices and total is the number available from the latest 100 announcements. With id, data is one notice and total is omitted.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param id query integer false "Notice ID"
// @Param current query integer false "Page number starting at 1"
// @Param pageSize query integer false "Default 5 and capped at 100"
// @Success 200 {object} v2board.NoticeResponse
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 404 {object} v2board.ErrorResponse "Resource no longer available"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/notice/fetch [get]
func (s *server) noticeFetch(ctx context.Context, r *request) (M, error) {
	type notice struct {
		ID        int64  `json:"id"`
		Title     string `json:"title"`
		Content   string `json:"content"`
		Popup     bool   `json:"popup"`
		CreatedAt int64  `json:"created_at"`
		UpdatedAt int64  `json:"updated_at"`
	}
	var l struct {
		List []notice `json:"announcements"`
	}
	if err := s.call(ctx, r, "GET", "/v1/public/announcement/list?page=1&size=100", nil, &l); err != nil {
		return nil, err
	}
	slices.SortStableFunc(l.List, func(a, b notice) int { return int(b.CreatedAt - a.CreatedAt) })
	out := []M{}
	for _, n := range l.List {
		m := M{"id": n.ID, "title": n.Title, "content": n.Content, "show": 1, "img_url": nil, "tags": nil, "created_at": n.CreatedAt / 1000, "updated_at": n.UpdatedAt / 1000}
		if n.Popup {
			m["tags"] = []string{"弹窗"}
		}
		if r.in["id"] != "" && r.num("id") == n.ID {
			return M{"data": m}, nil
		}
		out = append(out, m)
	}
	if r.in["id"] != "" {
		return nil, abort(404, "Notice not found")
	}
	size, page := r.num("pageSize"), max(r.num("current"), 1)
	if size <= 0 {
		size = 5
	}
	from := min(int64(len(out)), (page-1)*min(size, 100))
	return M{"data": out[from:min(int64(len(out)), from+min(size, 100))], "total": len(out)}, nil
}

// @Summary Get invite codes and commission statistics
// @Description Returns the existing referral code when available and a five-element stat array.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=v2board.InviteInfo}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/invite/fetch [get]
func (s *server) inviteFetch(ctx context.Context, r *request) (M, error) {
	p, err := s.profile(ctx, r)
	if err != nil {
		return nil, err
	}
	var c struct {
		Registers int64 `json:"registers"`
		Total     int64 `json:"total_commission"`
	}
	if err := s.call(ctx, r, "GET", "/v1/public/user/affiliate/count", nil, &c); err != nil {
		return nil, err
	}
	rate, codes := s.cfg.InviteRate, []M{}
	if p.Percent > 0 {
		rate = p.Percent
	}
	if p.ReferCode != "" {
		codes = append(codes, M{"id": 1, "user_id": 0, "code": p.ReferCode, "status": 0, "pv": 0, "created_at": p.CreatedAt / 1000, "updated_at": p.CreatedAt / 1000})
	}
	return M{"data": M{"codes": codes, "stat": []int64{c.Registers, c.Total, 0, rate, p.Commission}}}, nil
}

// @Summary Check a coupon against a plan
// @Description Quotes one unit of the specified plan. data.value is the calculated discount in minor currency units.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param code formData string true "Coupon code"
// @Param plan_id formData integer true "Plan ID to quote"
// @Success 200 {object} v2board.DataResponse{data=v2board.CouponInfo}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/coupon/check [post]
func (s *server) couponCheck(ctx context.Context, r *request) (M, error) {
	code := r.in["code"]
	if code == "" {
		return nil, abort(500, "优惠券不能为空")
	}
	var q struct {
		Off int64 `json:"coupon_discount"`
	}
	if err := s.call(ctx, r, "POST", "/v1/public/order/pre", M{"subscribe_id": r.num("plan_id"), "quantity": 1, "coupon": code}, &q); err != nil {
		return nil, err
	}
	return M{"data": M{"id": 0, "code": code, "name": code, "type": 1, "value": q.Off, "show": 1, "limit_use": nil, "limit_use_with_user": nil,
		"limit_plan_ids": nil, "limit_period": nil, "started_at": 0, "ended_at": s.now().Unix() + 86400, "created_at": 0, "updated_at": 0}}, nil
}

var months = map[string]int64{"month_price": 1, "quarter_price": 3, "half_year_price": 6, "year_price": 12, "two_year_price": 24, "three_year_price": 36}

// @Summary Create a legacy order draft
// @Description Returns an opaque trade_no for checkout, checks, detail and cancellation. Unredeemed drafts expire after two hours. For a deposit, omit plan_id or use 0 and send deposit_amount. For a plan, supply its id and period.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param plan_id formData integer false "Plan ID, or 0 for a deposit"
// @Param deposit_amount formData integer false "Positive deposit in minor currency units, required for a deposit"
// @Param period formData string false "Required for a plan: month_price, quarter_price, half_year_price, year_price, two_year_price, three_year_price, onetime_price or reset_price"
// @Param coupon_code formData string false "Optional coupon for a plan purchase or renewal"
// @Success 200 {object} v2board.DataResponse{data=string}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/order/save [post]
func (s *server) orderSave(ctx context.Context, r *request) (M, error) {
	var nonce [16]byte
	rand.Read(nonce[:])
	d := &draft{Nonce: hex.EncodeToString(nonce[:]), At: s.now().Unix(), Coupon: strings.TrimSpace(r.in["coupon_code"]), Quantity: 1}
	want, per := r.num("plan_id"), r.in["period"]
	if want == 0 {
		if d.Kind, d.Plan, d.Coupon = 'd', r.num("deposit_amount"), ""; d.Plan <= 0 {
			return nil, abort(500, "订单创建失败，充值金额必须大于 0")
		}
		return s.issueDraft(ctx, d)
	}
	subs, err := s.subscriptions(ctx, r)
	if err != nil {
		return nil, err
	}
	l, err := s.plans(ctx, r)
	if err != nil {
		return nil, err
	}
	// The app names the plan on display; the user may hold its dedicated copy.
	own := primary(slices.DeleteFunc(slices.Clone(subs), func(x subscription) bool { return shown(&x.Plan, l) != want }))
	if per == "reset_price" {
		if own == nil || own.Status == 3 {
			return nil, abort(500, "订阅已过期或无有效订阅，无法购买重置包")
		}
		d.Kind, d.Plan, d.Sub, d.Coupon = 'r', own.PlanID, own.ID, ""
		return s.issueDraft(ctx, d)
	}
	var p *plan
	if own != nil {
		p = &own.Plan
		d.Kind, d.Plan, d.Sub = 'n', own.PlanID, own.ID
		if !p.Sell {
			return nil, abort(500, "该订阅无法续费，请更换其它订阅")
		}
		if own.Status == 3 && !p.Show {
			return nil, abort(500, "订阅已过期，请更换其它订阅")
		}
	} else {
		for i := range l {
			if l[i].ID == want {
				p = &l[i]
			}
		}
		if p == nil {
			return nil, abort(500, "订阅计划不存在")
		}
		d.Kind, d.Plan = 'p', want
		if p.Inventory == 0 {
			return nil, abort(500, "当前商品已售罄")
		}
	}
	q, ok := int64(1), per == "onetime_price"
	if !ok {
		if m, known := months[per]; known {
			q, ok = p.quantity(m)
		}
	}
	if _, priced := p.price(q); !ok || !priced || (per == "onetime_price") != p.oneTime() {
		return nil, abort(500, "该订阅周期无法进行购买，请选择其它周期")
	}
	d.Quantity = q
	if d.Coupon != "" {
		if _, _, _, err := s.quote(ctx, r, d); err != nil {
			return nil, err
		}
	}
	return s.issueDraft(ctx, d)
}

// @Summary Pay a legacy draft or pending order
// @Description type=-1 returns boolean true for a paid balance order. type=0 returns a QR payload and type=1 a redirect URL. A covered plan draft uses the wallet automatically. A native pending order uses its recorded payment method.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param trade_no formData string true "Draft identifier or native order number"
// @Param method formData integer false "Payment method ID, required for a draft not covered by the wallet"
// @Success 200 {object} v2board.CheckoutResponse
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 409 {object} v2board.ErrorResponse "Order conflict"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/order/checkout [post]
func (s *server) orderCheckout(ctx context.Context, r *request) (M, error) {
	trade, method := r.in["trade_no"], r.num("method")
	d, ok := parseDraft(trade)
	if !ok { // an order made on the website: it already has a payment
		return s.pay(ctx, r, trade)
	}
	if d.At > s.now().Unix() || s.now().Unix()-d.At > draftLife {
		return nil, abort(500, "订单不存在或已支付")
	}
	o, _, err := s.lookup(ctx, r)
	if err != nil {
		return nil, err
	}
	if o != nil {
		if o.status() != 0 {
			return nil, abort(500, "订单不存在或已支付")
		}
		if o.Payment.ID != method && o.Payment.ID != -1 {
			return nil, abort(409, "该订单已选择其他支付方式，请取消后重新下单")
		}
		return s.pay(ctx, r, o.OrderNo)
	}
	_, total, _, err := s.quote(ctx, r, d)
	if err != nil {
		return nil, err
	}
	// As in v2board, a balance that covers the order pays it.
	if bal, err := s.paidByBalance(ctx, r, d, total); err != nil {
		return nil, err
	} else if bal {
		method = -1
	} else if method <= 0 {
		return nil, abort(500, "支付方式不可用")
	}
	key, err := d.key(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.drafts.begin(ctx, key); err != nil {
		return nil, err
	}
	defer s.drafts.finish(ctx, key)
	return s.create(ctx, d, method)
}

func (s *server) pay(ctx context.Context, r *request, orderNo string) (M, error) {
	var c struct {
		Type string `json:"type"`
		URL  string `json:"checkout_url"`
	}
	body := M{"orderNo": orderNo, "returnUrl": s.cfg.AppURL + "/orders/" + url.PathEscape(orderNo)}
	if err := s.call(ctx, r, "POST", "/v1/public/portal/order/checkout", body, &c); err != nil {
		return nil, err
	}
	return paymentResult(c.Type, c.URL)
}

func paymentResult(typ, checkoutURL string) (M, error) {
	switch typ {
	case "balance":
		return M{"type": -1, "data": true}, nil
	case "qr":
		return M{"type": 0, "data": checkoutURL}, nil
	case "url":
		return M{"type": 1, "data": checkoutURL}, nil
	}
	return nil, abort(500, "支付方式不可用")
}

// lookup finds the order behind a trade_no: a PPanel order, a draft without
// one yet, or neither.
func (s *server) lookup(ctx context.Context, r *request) (*order, *draft, error) {
	trade := r.in["trade_no"]
	d, ok := parseDraft(trade)
	if ok {
		key, err := d.key(ctx)
		if err != nil {
			return nil, nil, err
		}
		trade, err = s.billing.OwnOrderNumberByKey(ctx, key)
		if err != nil || trade == "" {
			return nil, d, err
		}
	}
	var o order
	err := s.call(ctx, r, "GET", "/v1/public/order/detail?order_no="+url.QueryEscape(trade), nil, &o)
	return &o, d, err
}

func (s *server) draftStatus(ctx context.Context, d *draft) (int, error) {
	if d.At > s.now().Unix() || s.now().Unix()-d.At > draftLife {
		return 2, nil
	}
	key, err := d.key(ctx)
	if err != nil {
		return 0, err
	}
	exists, err := s.drafts.exists(ctx, key)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 2, nil
	}
	return 0, nil
}

func (s *server) issueDraft(ctx context.Context, d *draft) (M, error) {
	key, err := d.key(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.drafts.issue(ctx, key); err != nil {
		return nil, err
	}
	return M{"data": d.String()}, nil
}

// @Summary Get the legacy order status
// @Description data is 0 for pending, 1 for paid, 2 for closed/cancelled or expired draft, and 3 for finished.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param trade_no query string true "Draft identifier or native order number"
// @Success 200 {object} v2board.DataResponse{data=integer}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/order/check [get]
func (s *server) orderCheck(ctx context.Context, r *request) (M, error) {
	o, d, err := s.lookup(ctx, r)
	if err != nil {
		return nil, err
	}
	if o != nil {
		return M{"data": o.status()}, nil
	}
	status, err := s.draftStatus(ctx, d)
	return M{"data": status}, err
}

// @Summary Get a legacy order or draft
// @Description Returns the legacy order layout, including try_out_plan_id. Monetary amounts are in minor units and timestamps in Unix seconds.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param trade_no query string true "Draft identifier or native order number"
// @Success 200 {object} v2board.DataResponse{data=v2board.OrderInfo}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/order/detail [get]
func (s *server) orderDetail(ctx context.Context, r *request) (M, error) {
	o, d, err := s.lookup(ctx, r)
	if err != nil {
		return nil, err
	}
	l, err := s.plans(ctx, r)
	if err != nil {
		return nil, err
	}
	var m M
	if o != nil {
		m = o.v2(l)
		if d != nil {
			m["trade_no"] = d.String()
		}
		if o.Type == 4 {
			depositPlan(m)
		}
	} else {
		price, total, p, err := s.quote(ctx, r, d)
		if err != nil {
			return nil, err
		}
		fake := order{OrderNo: d.String(), Type: d.typ(), Quantity: d.Quantity, Price: price, Amount: total, Discount: price - total,
			Status: 1, CreatedAt: d.At * 1000, UpdatedAt: d.At * 1000}
		if p != nil {
			fake.Plan, fake.PlanID = *p, p.ID
		}
		m = fake.v2(l)
		m["status"], err = s.draftStatus(ctx, d)
		if err != nil {
			return nil, err
		}
		if d.Kind == 'd' {
			depositPlan(m)
		} else if bal, err := s.paidByBalance(ctx, r, d, total); err != nil {
			return nil, err
		} else if bal {
			m["balance_amount"], m["total_amount"] = orNil(total), 0
		}
	}
	m["try_out_plan_id"] = 0
	return M{"data": m}, nil
}

// @Summary List recent legacy orders
// @Description Returns up to 100 materialized orders, most recent first. The optional status filter uses legacy status numbers.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param status query integer false "Filter by status (0 pending, 1 paid, 2 closed, 3 finished)"
// @Success 200 {object} v2board.DataResponse{data=[]v2board.OrderInfo}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/order/fetch [get]
func (s *server) orderFetch(ctx context.Context, r *request) (M, error) {
	orders, err := s.orders(ctx, r, 100)
	if err != nil {
		return nil, err
	}
	l, err := s.plans(ctx, r)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for i := range orders {
		if m := orders[i].v2(l); r.in["status"] == "" || r.in["status"] == fmt.Sprint(m["status"]) {
			out = append(out, m)
		}
	}
	return M{"data": out}, nil
}

// @Summary Cancel a pending legacy order or draft
// @Description Returns true when the pending order or draft has been cancelled.
// @Tags v2board
// @Description The adapter also accepts these fields in a JSON object or the query string.
// @Accept x-www-form-urlencoded,mpfd,json
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Param trade_no formData string true "Draft identifier or native order number"
// @Success 200 {object} v2board.DataResponse{data=boolean}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 422 {object} v2board.ErrorResponse "Invalid input"
// @Failure 409 {object} v2board.ErrorResponse "Order conflict"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/order/cancel [post]
func (s *server) orderCancel(ctx context.Context, r *request) (M, error) {
	o, d, err := s.lookup(ctx, r)
	if err != nil {
		return nil, err
	}
	if d != nil && o == nil {
		key, err := d.key(ctx)
		if err != nil {
			return nil, err
		}
		if err = s.drafts.cancel(ctx, key); err != nil {
			return nil, err
		}
		// A checkout can have committed since the first lookup. Once
		// admission is closed the re-read sees every successful create.
		o, _, err = s.lookup(ctx, r)
		if err != nil {
			return nil, err
		}
	}
	if o != nil {
		if o.status() != 0 {
			return nil, abort(500, "只可以取消待支付订单")
		}
		if err := s.call(ctx, r, "POST", "/v1/public/order/close", M{"orderNo": o.OrderNo}, nil); err != nil {
			return nil, err
		}
	}
	return M{"data": true}, nil
}

// @Summary List available external payment methods
// @Description Returns positive payment IDs accepted by checkout. The wallet is applied automatically when applicable.
// @Tags v2board
// @Produce json
// @Security BearerAuth
// @Security V2BoardAuthData
// @Success 200 {object} v2board.DataResponse{data=[]v2board.PaymentMethod}
// @Failure 403 {object} v2board.ErrorResponse "Session missing, invalid or expired"
// @Failure 500 {object} v2board.ErrorResponse "Legacy operation rejected or upstream request failed"
// @Router /api/v1/user/order/getPaymentMethod [get]
func (s *server) paymentMethods(ctx context.Context, r *request) (M, error) {
	var l struct {
		List []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Platform   string `json:"platform"`
			Icon       string `json:"icon"`
			FeePercent int64  `json:"fee_percent"`
			FeeAmount  int64  `json:"fee_amount"`
		}
	}
	if err := s.call(ctx, r, "GET", "/v1/public/payment/methods", nil, &l); err != nil {
		return nil, err
	}
	out := []M{}
	for _, p := range l.List {
		if p.ID <= 0 { // the balance is spent by itself, see orderCheckout
			continue
		}
		m := M{"id": p.ID, "name": p.Name, "payment": p.Platform, "icon": nil, "handling_fee_fixed": orNil(p.FeeAmount), "handling_fee_percent": orNil(p.FeePercent)}
		if p.Icon != "" {
			m["icon"] = p.Icon
		}
		out = append(out, m)
	}
	return M{"data": out}, nil
}

// --- server ----------------------------------------------------------------

func (s *server) handler() http.Handler {
	routes := s.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
		rt, ok := routes[path]
		out, err := s.serve(r, rt, ok, path)
		code := 200
		if err != nil {
			ae := asV2(err, rt.auth)
			if code, out = ae.code, (M{"message": ae.msg}); code == 422 {
				out["errors"] = M{}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache, private")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(out)

	})
}

func (s *server) serve(r *http.Request, rt route, ok bool, path string) (M, error) {
	in, err := parseInput(r)
	if err != nil {
		return nil, abort(422, "参数错误")
	}
	q := &request{Request: r, in: in}
	if !ok || rt.auth || strings.HasPrefix(path, "user/") {
		if q.token = in["auth_data"]; q.token == "" {
			q.token = r.Header.Get("Authorization")
		}
	}
	switch {
	case !ok && strings.HasPrefix(path, "user/"):
		return nil, abort(500, "此功能请前往官网操作")
	case !ok:
		return nil, abort(404, "Not Found")
	case r.Method != rt.method:
		return nil, abort(405, "Method Not Allowed")
	case rt.auth && q.token == "":
		return nil, abort(403, msgLogin)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if rt.auth {
		var err error
		ctx, err = s.authenticate(ctx, q.token)
		if err != nil {
			return nil, abort(http.StatusForbidden, msgLogin)
		}
	}
	return rt.fn(ctx, q)
}
