package convert

import (
	"html"
	"regexp"
	"strings"
)

var (
	// A button that copies the subscription link.
	copyButton = regexp.MustCompile(`(?is)<(button|a)\b[^>]*\bonclick\s*=[^>]*\{\{\s*(?:subscribeUrl|urlEncodeSubscribeUrl|safeBase64SubscribeUrl|subscribeToken)\s*\}\}[^>]*>.*?</(?:button|a)>`)
	// An import link to a client, whose address holds the subscription.
	importLink  = regexp.MustCompile(`(?is)<a\b[^>]*\bhref\s*=\s*["'][^"']*\{\{[^"']*["'][^>]*>(.*?)</a>`)
	mdLink      = regexp.MustCompile(`\[([^\]\n]*)\]\([^)\n]*\{\{[^)\n]*\)`)
	tag         = regexp.MustCompile(`(?s)<[^>]*>`)
	siteName    = regexp.MustCompile(`\{\{\s*siteName\s*\}\}`)
	subscribe   = regexp.MustCompile(`\{\{\s*(?:subscribeUrl|urlEncodeSubscribeUrl|safeBase64SubscribeUrl|subscribeToken)\s*\}\}`)
	onclick     = regexp.MustCompile(`(?i)\bon[a-z]+\s*=\s*["']`)
	clientLink  = regexp.MustCompile(`(?i)["'(](?:clash|clashmeta|sing-box|shadowrocket|quantumult(?:-x)?|surge|surge3|loon|stash|v2rayng|hiddify|sub|karing|streisand)://`)
	accessBlock = regexp.MustCompile(`<!--\s*access start\s*-->`)
)

// HasPlaceholder reports whether v2board fills something in body per user.
func HasPlaceholder(body string) bool { return strings.Contains(body, "{{") }

// Document rewrites what v2board filled in per user into links to the page
// that shows the subscription.
func Document(body, name, page, text string) string {
	link := func(label string) string {
		label = strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString(label, " "))), " ")
		label = strings.TrimSpace(subscribe.ReplaceAllString(label, ""))
		s := "前往「" + text + "」"
		if label != "" {
			s = label + "：" + s
		}
		return `<a href="` + html.EscapeString(page) + `">` + html.EscapeString(s) + `</a>`
	}
	body = copyButton.ReplaceAllStringFunc(body, func(m string) string { return link(m) })
	body = importLink.ReplaceAllStringFunc(body, func(m string) string { return link(importLink.FindStringSubmatch(m)[1]) })
	body = mdLink.ReplaceAllStringFunc(body, func(m string) string { return link(mdLink.FindStringSubmatch(m)[1]) })
	body = siteName.ReplaceAllLiteralString(body, html.EscapeString(name))
	return subscribe.ReplaceAllStringFunc(body, func(string) string { return link("") })
}

func (c *converter) convertDocuments() {
	t := c.table("document", "id", "title", "content", "tags", "show", "created_at", "updated_at")
	languages := map[string]bool{}
	for _, r := range c.d.T("v2_knowledge").All() {
		did, body := r.ID(), r.Str("body")
		if HasPlaceholder(body) {
			if c.cfg.Docs.SubscriptionURL == "" {
				c.block("doc-url", id(did), "文档里有订阅占位符：请在配置 docs.subscription_url 填“我的订阅”页面的地址")
			}
			body = Document(body, c.site.Str("app_name", ""), c.cfg.Docs.SubscriptionURL, c.cfg.Docs.SubscriptionText)
		}
		if HasPlaceholder(body) {
			c.ask("doc-placeholder", id(did), "改写后仍有 {{占位符}}，用户会看到原文；请在 v2board 里改文档")
		}
		if accessBlock.MatchString(body) {
			c.ask("doc-access-block", id(did), "文档有 <!--access start--> 仅有效订阅可见的内容，在 PPanel 里所有人都能看到")
		}
		if onclick.MatchString(body) || clientLink.MatchString(body) {
			c.warn("doc-script", id(did), "文档含 onclick 之类的脚本或客户端唤起链接，PPanel 前端可能会去掉，请人工看一遍")
		}
		if len(body) > 65535 {
			c.block("doc-long", id(did), "改写后的文档超过 64 KB")
		}
		languages[r.Str("language")] = true
		t.add(did, r.Str("title"), body, r.Str("category"), flag(r.Int("show") == 1), c.time(r.Int("created_at")), c.time(r.Int("updated_at")))
	}
	if len(languages) > 1 {
		c.count(Warn, "doc-languages", "文档有多种语言：PPanel 不分语言，会全部显示", int64(len(languages)))
	}
	n := c.table("announcement", "id", "title", "content", "show", "pinned", "popup", "created_at", "updated_at")
	images := int64(0)
	for _, r := range c.d.T("v2_notice").All() {
		if r.Str("img_url") != "" {
			images++
		}
		n.add(r.ID(), r.Str("title"), r.Str("content"), flag(r.Int("show") == 1), 0, flag(strings.Contains(decodeTags(r.Str("tags")), c.cfg.NoticePopupTag)), c.time(r.Int("created_at")), c.time(r.Int("updated_at")))
	}
	c.count(Warn, "notice-image", "公告的题图（img_url）PPanel 没有对应，不导入", images)
}
