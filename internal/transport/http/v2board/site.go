package v2board

import (
	"strings"

	conf "github.com/perfect-panel/backend/internal/infra/v2boardcfg"
)

func FromSite(s conf.Site) Settings {
	on := func(k string) int { return flag(s.On(k)) }
	null := func(k string) any {
		if s.Has(k) {
			return s.Str(k, "")
		}
		return nil
	}
	var suffix []string
	white := any(0)
	if s.On("email_whitelist_enable") {
		suffix = s.List("email_whitelist_suffix")
		white = suffix
	}
	first, _, _ := strings.Cut(s.Str("subscribe_url", ""), ",")
	if first = strings.TrimRight(strings.TrimSpace(first), "/"); first == "" {
		first = s.AppURL()
	}
	withdraw := s.List("commission_withdraw_method")
	if withdraw == nil {
		withdraw = []string{}
	}
	return Settings{
		Guest: M{"tos_url": null("tos_url"), "is_email_verify": on("email_verify"), "is_invite_force": on("invite_force"), "email_whitelist_suffix": white,
			"is_recaptcha": 0, "recaptcha_site_key": nil, "app_description": null("app_description"), "app_url": null("app_url"), "logo": null("logo")},
		Comm: M{"is_telegram": on("telegram_bot_enable"), "telegram_discuss_link": null("telegram_discuss_link"), "stripe_pk": nil, "withdraw_methods": withdraw,
			"withdraw_close": on("withdraw_close_enable"), "currency": s.Str("currency", "CNY"), "currency_symbol": s.Str("currency_symbol", "¥"),
			"commission_distribution_enable": 0, "commission_distribution_l1": nil, "commission_distribution_l2": nil, "commission_distribution_l3": nil},
		AppURL: s.AppURL(), SubURL: first + s.SubscribePath() + "?token=", InviteRate: s.Int("invite_commission", 10),
		GmailLimit: s.On("email_gmail_limit_enable"), Suffixes: suffix,
	}
}
