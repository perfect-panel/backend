package convert

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
)

// PaymentToken is stable: it depends on the source row only, so the callback
// URL given to the gateway survives every rerun.
func PaymentToken(pid int64, uuid string) string {
	h := sha256.Sum256([]byte("v2b2ppanel/payment/" + id(pid) + "/" + uuid))
	t := base64.RawURLEncoding.EncodeToString(h[:])
	return strings.NewReplacer("-", "a", "_", "b").Replace(t)[:16]
}

var epayType = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)

func (c *converter) convertPayments() {
	t := c.table("payment", "id", "name", "platform", "description", "icon", "domain", "config", "fee_mode", "fee_percent", "fee_amount", "sort", "enable", "token")
	rows := c.d.T("v2_payment").All()
	slices.SortStableFunc(rows, func(a, b v2b.Row) int { return cmp.Compare(sortOf(a), sortOf(b)) })
	n := int64(0)
	for _, p := range rows {
		pid := p.ID()
		if p.Str("payment") != "EPay" {
			level := c.warn
			if p.Int("enable") == 1 {
				level = c.ask
			}
			level("payment-unsupported", id(pid)+" "+p.Str("payment"), "支付方式在 PPanel 没有可直接迁移的等价物，不导入；请在 PPanel 后台重新配置")
			continue
		}
		var cfg map[string]any
		if err := json.Unmarshal([]byte(p.Str("config")), &cfg); err != nil {
			c.block("payment-config", id(pid), "支付配置不是 JSON")
			continue
		}
		typ := text(cfg["type"])
		if v := c.cfg.Payments.EPayTypes[id(pid)]; v != "" {
			typ = v
		}
		if !epayType.MatchString(typ) {
			c.block("payment-type", id(pid), "EPay 没有支付类型（alipay/wxpay/…）：请填配置 payments.epay_types")
		}
		for _, k := range []string{"pid", "url", "key"} {
			if text(cfg[k]) == "" {
				c.block("payment-config", id(pid), "EPay 缺少 pid、url 或 key")
			}
		}
		domain := strings.TrimRight(strings.TrimSpace(p.Str("notify_domain")), "/")
		if domain == "" {
			domain = strings.TrimRight(c.cfg.Payments.NotifyDomain, "/")
		}
		if domain == "" {
			domain = c.site.AppURL()
		}
		if !strings.HasPrefix(domain, "http") {
			c.block("payment-domain", id(pid), "支付回调域名为空：请填配置 payments.notify_domain（含 https://）")
		}
		pct, _ := strconv.ParseFloat(p.Str("handling_fee_percent"), 64)
		if pct != math.Trunc(pct) {
			c.ask("payment-fee", id(pid), "手续费百分比不是整数，PPanel 只能存整数；接受后四舍五入")
		}
		fixed, percent := p.Int("handling_fee_fixed"), int64(math.Round(pct))
		mode := 0
		switch {
		case fixed > 0 && percent > 0:
			mode = 3
		case fixed > 0:
			mode = 2
		case percent > 0:
			mode = 1
		}
		b := jsonText(map[string]string{"pid": text(cfg["pid"]), "url": text(cfg["url"]), "key": text(cfg["key"]), "type": typ})
		n++
		t.add(pid, clip(p.Str("name"), 100), "EPay", "", clip(p.Str("icon"), 255), domain, b, mode, percent, fixed, n, 0, PaymentToken(pid, p.Str("uuid")))
		c.warn("payment-disabled", id(pid), "EPay 以停用状态导入；在网关确认新的回调地址、测试一笔之后再启用")
	}
}

func sortOf(p v2b.Row) int64 {
	if p.Null("sort") {
		return p.ID()
	}
	return p.Int("sort")
}

func jsonText(v any) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return strings.TrimSpace(b.String())
}

// Email is PPanel's e-mail method: the keys are merged into its stored config.
type Email struct{ Config map[string]any }

//go:embed mail_verify.html
var mailVerify string

//go:embed mail_expire.html
var mailExpire string

//go:embed mail_traffic.html
var mailTraffic string

//go:embed mail_maintenance.html
var mailMaintenance string

// mailFields are what PPanel fills in for each template.
var mailFields = map[string]string{"verify": "Code", "expire": "ExpireDate", "traffic": "SiteName", "maintenance": "MaintenanceDate"}

func (c *converter) mailTemplate(kind, file, def string) string {
	t := def
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			c.block("mail-template", kind, "读不到邮件模板文件")
			return def
		}
		t = string(b)
	}
	data := map[string]any{"Type": 1, "SiteName": "X", "SiteLogo": "X", "Code": "X", "Expire": "X", "ExpireDate": "X", "MaintenanceDate": "X", "MaintenanceTime": "X"}
	tpl, err := template.New(kind).Option("missingkey=error").Parse(t)
	var out strings.Builder
	if err == nil {
		err = tpl.Execute(&out, data)
	}
	if err != nil || strings.TrimSpace(out.String()) == "" || !strings.Contains(t, "."+mailFields[kind]) {
		c.block("mail-template", kind, "邮件模板为空、语法不对或缺少必需的变量：PPanel 会发出空白邮件")
	}
	return t
}

func (c *converter) convertSettings() {
	s := c.site
	b := func(v bool) string { return strconv.FormatBool(v) }
	n := func(k string, def int64) string { return id(s.Int(k, def)) }
	set := func(cat, key, value string) { c.out.Settings = append(c.out.Settings, Setting{cat, key, value}) }
	set("site", "SiteName", s.Str("app_name", "V2Board"))
	set("site", "SiteDesc", s.Str("app_description", ""))
	if s.Has("logo") {
		set("site", "SiteLogo", s.Str("logo", ""))
	}
	set("site", "Host", s.Str("app_url", ""))
	set("subscribe", "SubscribePath", s.SubscribePath())
	set("subscribe", "SubscribeDomain", regexp.MustCompile(`https?://`).ReplaceAllString(strings.ReplaceAll(s.Str("subscribe_url", ""), ",", "\n"), ""))
	set("register", "StopRegister", b(s.On("stop_register")))
	set("register", "EnableIpRegisterLimit", b(s.On("register_limit_by_ip_enable")))
	set("register", "IpRegisterLimit", n("register_limit_count", 3))
	set("register", "IpRegisterLimitDuration", n("register_limit_expire", 60))
	set("invite", "ForcedInvite", b(s.On("invite_force")))
	set("invite", "ReferralPercentage", n("invite_commission", 10))
	set("invite", "OnlyFirstPurchase", b(s.Int("commission_first_time_enable", 1) == 1))
	set("invite", "WithdrawalMethod", strings.Join(s.List("commission_withdraw_method"), ","))
	currency := s.Str("currency", "CNY")
	set("currency", "Currency", currency)
	set("currency", "CurrencyUnit", currency)
	set("currency", "CurrencySymbol", s.Str("currency_symbol", "¥"))
	set("server", "TrafficReportThreshold", n("server_node_report_min_traffic", 0))
	set("server", "NodePullInterval", n("server_pull_interval", 60))
	set("server", "NodePushInterval", n("server_push_interval", 60))

	if m := s.Int("show_subscribe_method", 0); m != 0 {
		c.ask("subscribe-otp", "", "v2board 用一次性/时间性订阅链接（show_subscribe_method）：PPanel 只认固定 token；接受后用户需要重新复制订阅链接")
	}
	if s.SubscribePath() == "/api/v1/client/subscribe" {
		c.warn("subscribe-path", "", "订阅路径在 /api/v1/ 下：nginx 必须把它单独转给 PPanel，不能随 /api/v1/ 一起转给 compat")
	}
	if s.On("recaptcha_enable") {
		c.warn("recaptcha", "", "v2board 开了 reCAPTCHA；PPanel 用 Turnstile，请在后台重新配置")
	}
	if s.On("telegram_bot_enable") {
		c.warn("telegram-bot", "", "Telegram 机器人要在 PPanel 后台重新配置（webhook 地址变了）")
	}
	if s.On("commission_distribution_enable") {
		c.warn("distribution", "", "三级分销 PPanel 没有，不导入")
	}
	if s.Has("server_token") && len(s.Str("server_token", "")) < 16 {
		c.warn("server-token", "", "v2board 的 server_token 少于 16 个字符；compat 沿用它")
	}
	for _, k := range []string{"try_out_plan_id"} {
		if s.Int(k, 0) != 0 {
			c.warn("try-out", "", "新用户试用套餐要在 PPanel 后台的注册设置里重新配置")
		}
	}
	mail := map[string]any{
		"enable_verify": s.On("email_verify"), "enable_domain_suffix": s.On("email_whitelist_enable"),
		"domain_suffix_list":            strings.Join(s.List("email_whitelist_suffix"), "\n"),
		"verify_email_template":         c.mailTemplate("verify", c.cfg.Mail.VerifyTemplate, mailVerify),
		"expiration_email_template":     c.mailTemplate("expire", c.cfg.Mail.ExpireTemplate, mailExpire),
		"traffic_exceed_email_template": c.mailTemplate("traffic", c.cfg.Mail.TrafficTemplate, mailTraffic),
		"maintenance_email_template":    c.mailTemplate("maintenance", c.cfg.Mail.MaintenanceTemplate, mailMaintenance),
		"verify_email_subject":          "{{.SiteName}} 邮箱验证码",
		"expiration_email_subject":      "{{.SiteName}} 订阅已到期",
		"traffic_exceed_email_subject":  "{{.SiteName}} 流量已用尽",
		"maintenance_email_subject":     "{{.SiteName}} 系统维护通知",
	}
	if s.Has("email_host") {
		enc := strings.ToLower(s.Str("email_encryption", ""))
		mail["platform"] = "smtp"
		mail["platform_config"] = map[string]any{"host": s.Str("email_host", ""), "port": s.Int("email_port", 465), "user": s.Str("email_username", ""),
			"pass": s.Str("email_password", ""), "from": s.Str("email_from_address", ""), "ssl": enc == "ssl" || enc == "tls"}
	} else {
		c.warn("mail-smtp", "", "v2board 设置里没有 SMTP（可能写在 .env）：请在 PPanel 后台配置邮件")
	}
	c.out.Email = &Email{mail}
}

func (c *converter) reportLost() {
	var renew, discount, staff, remarks, reminders, forever int64
	for _, u := range c.d.T("v2_user").All() {
		if u.Int("auto_renewal") == 1 {
			renew++
		}
		if u.Int("discount") > 0 {
			discount++
		}
		if u.Int("is_staff") == 1 {
			staff++
		}
		if u.Str("remarks") != "" {
			remarks++
		}
		if !u.Null("remind_expire") && u.Int("remind_expire") == 0 || !u.Null("remind_traffic") && u.Int("remind_traffic") == 0 {
			reminders++
		}
		if u.Null("expired_at") && u.Int("plan_id") > 0 && u.Int("u")+u.Int("d") < u.Int("transfer_enable") {
			forever++
		}
	}
	c.count(Warn, "lost-auto-renewal", "开了自动续费的用户：PPanel 没有，不会自动扣款", renew)
	c.count(Warn, "lost-discount", "有专属折扣的用户：PPanel 没有，之后按原价", discount)
	c.count(Warn, "lost-staff", "员工账号（is_staff）：PPanel 没有，变成普通用户", staff)
	c.count(Info, "lost-remarks", "有管理员备注的用户：不导入", remarks)
	c.count(Info, "lost-reminders", "关闭了到期/流量提醒的用户：PPanel 没有这个开关", reminders)
	c.count(Warn, "lost-carryover", "永久流量包还有剩余的用户：PPanel 续费不结转剩余流量", forever)
	c.count(Warn, "lost-giftcards", "礼品卡：PPanel 没有，未用的会作废", int64(c.d.T("v2_giftcard").Len()))
	c.count(Info, "lost-commission-log", "佣金日志行数：不导入（已付佣金金额在订单里保留）", c.d.Counts["v2_commission_log"])
	c.count(Info, "lost-traffic-log", "流量统计行数：不导入", c.d.Counts["v2_stat_user"]+c.d.Counts["v2_server_log"])
	if c.site.Int("surplus_enable", 1) == 1 {
		c.warn("lost-surplus", "", "升级套餐时的剩余价值抵扣：PPanel 没有")
	}
	if c.site.Int("plan_change_enable", 1) == 1 {
		c.warn("lost-plan-change", "", "用户自助更换套餐：PPanel 里是另买一个订阅")
	}
	if c.site.Has("deposit_bounus") {
		c.warn("lost-bonus", "", "充值赠送：PPanel 没有")
	}
	if c.site.Int("allow_new_period", 0) == 1 {
		c.warn("lost-new-period", "", "自助“新周期”提前重置：PPanel 没有")
	}
	c.warn("lost-other", "", "其他没有对应的功能：佣金划转到余额、余额部分抵扣、到期前邮件提醒（PPanel 只有 Telegram）、最近登录时间、工单等级")
	c.warn("lost-anchor", "", "订阅到期之后才续费的用户，PPanel 沿用旧的重置日，新周期里会多重置一次流量")
}
