// Package v2boardcfg contains the imported site settings and conversion policy.
package conf

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

type Config struct {
	SettingsFile string `yaml:"SettingsFile,omitempty"`
	Timezone     string `yaml:"-"` // PPanel AppLocation, also v2board's zone

	// Accept lists blockers the operator takes responsibility for, as "code"
	// or "code:id". Only blockers marked acceptable can be listed.
	Accept []string `yaml:"Accept,omitempty"`

	Plans struct {
		OrphanName         string `yaml:"orphan_name"`          // plan for users in term without a plan
		ResetPriceFallback int64  `yaml:"reset_price_fallback"` // minor units, for plans without any price
	} `yaml:"plans"`
	Orders struct {
		ManualMarks        []string `yaml:"manual_marks"`
		CommissionPrefixes []string `yaml:"commission_prefixes"`
	} `yaml:"orders"`
	Docs struct {
		SubscriptionURL  string `yaml:"subscription_url"`  // page that shows the subscription link
		SubscriptionText string `yaml:"subscription_text"` // its name in rewritten documents
	} `yaml:"docs"`
	NoticePopupTag string `yaml:"notice_popup_tag"`
	Nodes          struct {
		CertMode       string            `yaml:"cert_mode"` // file, self, http or dns
		CertModeByNode map[string]string `yaml:"cert_mode_by_node"`
	} `yaml:"nodes"`
	Payments struct {
		NotifyDomain string            `yaml:"notify_domain"`
		EPayTypes    map[string]string `yaml:"epay_types"` // payment id -> alipay, wxpay, ...
	} `yaml:"payments"`
	Mail struct {
		VerifyTemplate      string `yaml:"verify_template"`
		ExpireTemplate      string `yaml:"expire_template"`
		TrafficTemplate     string `yaml:"traffic_template"`
		MaintenanceTemplate string `yaml:"maintenance_template"`
	} `yaml:"mail"`
	loc *time.Location
}

var urlRe = regexp.MustCompile(`^(https?://[A-Za-z0-9.-]+(:[0-9]+)?)?(/[^\s"'<>]*)?$`)

// Finish applies defaults and checks values.
func (c *Config) Finish() error {
	if c.Timezone == "" {
		return errors.New("配置里必须填 timezone（例如 Asia/Shanghai）")
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return fmt.Errorf("timezone: %w", err)
	}
	c.loc = loc
	if c.Plans.ResetPriceFallback == 0 {
		c.Plans.ResetPriceFallback = 1000
	}
	if c.Plans.ResetPriceFallback < 0 {
		return errors.New("plans.reset_price_fallback 必须大于 0")
	}
	if c.Orders.ManualMarks == nil {
		c.Orders.ManualMarks = []string{"manual_operation"}
	}
	if c.NoticePopupTag == "" {
		c.NoticePopupTag = "弹窗"
	}
	if c.Docs.SubscriptionText == "" {
		c.Docs.SubscriptionText = "我的订阅"
	}
	if c.Docs.SubscriptionURL == "" {
		c.Docs.SubscriptionURL = "/user/my-subscriptions"
	}
	if !urlRe.MatchString(c.Docs.SubscriptionURL) {
		return errors.New("docs.subscription_url 不是路径或 http(s) 地址")
	}
	modes := map[string]bool{"": true, "file": true, "self": true, "http": true, "dns": true}
	if !modes[c.Nodes.CertMode] {
		return errors.New("nodes.cert_mode 只能是 file、self、http 或 dns")
	}
	for k, m := range c.Nodes.CertModeByNode {
		if m == "" || !modes[m] {
			return fmt.Errorf("nodes.cert_mode_by_node[%s] 只能是 file、self、http 或 dns", k)
		}
	}
	return nil
}

// Location is the configured time zone.
func (c *Config) Location() *time.Location { return c.loc }

// Accepted reports whether the operator accepted blocker code for id.
func (c *Config) Accepted(code, id string) bool {
	for _, a := range c.Accept {
		if a == code || id != "" && a == code+":"+id {
			return true
		}
	}
	return false
}
