package convert

import (
	"crypto/sha256"
	"encoding/hex"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	"github.com/perfect-panel/backend/internal/module/subscription/entity/usersub"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
)

var (
	hex32  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hex64  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	bcrypt = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)
)

// PasswordAlgo is PPanel's algorithm for a v2board password, with its salt.
// PPanel checks md5, md5salt and sha256 exactly as v2board does.
func PasswordAlgo(algo, salt, hash string) (string, string, bool) {
	switch algo {
	case "":
		switch {
		case bcrypt.MatchString(hash):
			return "bcrypt", "", true
		case strings.HasPrefix(hash, "$argon2id$"):
			return "argon2id", "", true
		}
	case "md5":
		return "md5", "", hex32.MatchString(hash)
	case "md5salt":
		return "md5salt", salt, hex32.MatchString(hash) && len(salt) <= 20
	case "sha256":
		return "sha256", "", hex64.MatchString(hash)
	}
	return "bcrypt", "", false
}

func validEmail(e string) bool {
	if strings.Count(e, "@") != 1 || len(e) > 254 {
		return false
	}
	for i := range len(e) {
		if e[i] <= ' ' || e[i] >= 0x7f {
			return false
		}
	}
	a, err := mail.ParseAddress(e)
	return err == nil && strings.EqualFold(a.Address, e)
}

func (c *converter) convertUsers() {
	user := c.table("user", "id", "password", "algo", "salt", "refer_code", "referer_id", "referral_percentage", "only_first_purchase", "enable", "is_admin", "valid_email", "created_at", "updated_at")
	auth := c.table("user_auth_methods", "user_id", "auth_type", "auth_identifier", "verified", "created_at", "updated_at")
	wallet := c.table("user_wallet", "user_id", "balance", "gift_amount", "commission")
	codes := c.referCodes()
	emails, telegrams, tokens, uuids := map[string]int64{}, map[string]int64{}, map[string]int64{}, map[string]int64{}
	admins := 0
	dup := func(seen map[string]int64, key, code, msg string, uid int64) {
		if first, ok := seen[key]; ok {
			c.block(code, id(first), msg)
			c.block(code, id(uid), msg)
			return
		}
		seen[key] = uid
	}
	sysRate, sysFirst := c.site.Int("invite_commission", 10), c.site.Int("commission_first_time_enable", 1) == 1
	for _, u := range c.d.T("v2_user").All() {
		uid := u.ID()
		email := strings.ToLower(strings.TrimSpace(u.Str("email")))
		dup(emails, email, "email-duplicate", "邮箱转小写、去空格后重复；PPanel 不允许", uid)
		if !validEmail(email) {
			c.ask("email-invalid", id(uid), "邮箱不是 PPanel 能接受的地址，用户可能无法登录")
		}
		algo, salt, ok := PasswordAlgo(u.Str("password_algo"), u.Str("password_salt"), u.Str("password"))
		if !ok {
			c.ask("password-unknown", id(uid), "密码算法或格式 PPanel 认不出；接受后这些用户只能走“忘记密码”")
		}
		if !u.Null("telegram_id") {
			dup(telegrams, u.Str("telegram_id"), "telegram-duplicate", "同一个 Telegram 绑定了多个用户", uid)
		}
		dup(tokens, fold(u.Str("token")), "token-duplicate", "订阅 token 重复（忽略大小写）", uid)
		dup(uuids, fold(u.Str("uuid")), "uuid-duplicate", "用户 uuid 重复；PPanel 要求唯一", uid)
		if !usersub.AcceptableToken(u.Str("token")) || u.Str("uuid") == "" {
			c.block("token-empty", id(uid), "订阅 token 不符合 PPanel 要求或用户缺少 UUID")
		}
		if u.Int("balance") < 0 || u.Int("commission_balance") < 0 {
			c.warn("wallet-negative", id(uid), "余额或佣金是负数，原样导入")
		}
		var referer any
		if n := u.Int("invite_user_id"); n > 0 {
			if _, ok := c.users[n]; ok {
				referer = n
			} else {
				c.warn("inviter-missing", id(uid), "邀请人已不存在，邀请关系不导入")
			}
		}
		// PPanel reads the user's own rate and first-purchase flag together:
		// both, or neither when the rate is 0.
		rate, first := u.Int("commission_rate"), sysFirst
		switch u.Int("commission_type") {
		case 1:
			first = false
		case 2:
			first = true
		}
		if rate == 0 && u.Int("commission_type") != 0 {
			rate = sysRate
		}
		if rate < 0 || rate > 100 {
			c.warn("commission-rate", id(uid), "返佣比例不在 0–100，按边界值导入")
			rate = min(max(rate, 0), 100)
		}
		if u.Int("is_admin") == 1 && u.Int("banned") == 0 {
			admins++
		}
		at, up := c.time(u.Int("created_at")), c.time(u.Int("updated_at"))
		user.add(uid, u.Str("password"), algo, salt, codes[uid], referer, rate, flag(first), flag(u.Int("banned") == 0), flag(u.Int("is_admin") == 1), 1, at, up)
		auth.add(uid, "email", email, 1, at, up)
		if !u.Null("telegram_id") {
			auth.add(uid, "telegram", u.Str("telegram_id"), 1, at, up)
		}
		wallet.add(uid, u.Int("balance"), int64(0), u.Int("commission_balance"))
	}
	if admins == 0 {
		c.block("no-admin", "", "没有未封禁的管理员，导入后无人能进后台")
	}
}

// referCodes picks one unique code per user: the oldest unused one, else the
// oldest; a generated one when the user has none that fits.
func (c *converter) referCodes() map[int64]string {
	out, taken := map[int64]string{}, map[string]bool{}
	best := map[int64]v2b.Row{}
	many := int64(0)
	for _, r := range c.d.T("v2_invite_code").All() {
		uid, code := r.Int("user_id"), strings.TrimSpace(r.Str("code"))
		if _, ok := c.users[uid]; !ok {
			continue
		}
		if code == "" || runes(code) > 20 {
			c.warn("invite-code-long", id(uid), "邀请码为空或超过 PPanel 的 20 个字符，不能沿用")
			continue
		}
		b, ok := best[uid]
		if ok {
			many++
		}
		if !ok || b.Int("status") != 0 && r.Int("status") == 0 {
			best[uid] = r
		}
	}
	c.count(Warn, "invite-codes-extra", "多余的邀请码：PPanel 每人只有一个，其余链接失效", many)
	for _, u := range c.d.T("v2_user").All() {
		if b, ok := best[u.ID()]; ok {
			code := strings.TrimSpace(b.Str("code"))
			if taken[fold(code)] {
				c.warn("invite-code-duplicate", id(u.ID()), "邀请码与别人的重复，换成新码")
				continue
			}
			taken[fold(code)] = true
			out[u.ID()] = code
		}
	}
	for _, u := range c.d.T("v2_user").All() {
		if out[u.ID()] != "" {
			continue
		}
		for n := 0; ; n++ { // from the user's own data, so a rerun gives the same code
			h := sha256.Sum256([]byte("refer/" + id(u.ID()) + "/" + u.Str("uuid") + "/" + strconv.Itoa(n)))
			code := "u" + strconv.FormatInt(u.ID()+1000000, 36) + hex.EncodeToString(h[:2])
			if !taken[code] {
				taken[code] = true
				out[u.ID()] = code
				break
			}
		}
	}
	return out
}
