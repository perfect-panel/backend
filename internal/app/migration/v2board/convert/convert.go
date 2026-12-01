// Package convert maps v2board's rows to PPanel's. It is pure: no database,
// no clock and no randomness, so the same input always gives the same output.
package convert

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
	conf "github.com/perfect-panel/backend/internal/infra/v2boardcfg"
)

// Table is rows for one PPanel table.
type Table struct {
	Name string
	Cols []string
	Rows [][]any
}

func (t *Table) add(v ...any) {
	if len(v) != len(t.Cols) {
		panic(fmt.Sprintf("%s: %d values for %d columns", t.Name, len(v), len(t.Cols)))
	}
	t.Rows = append(t.Rows, v)
}

// Setting is one row of PPanel's system table.
type Setting struct{ Category, Key, Value string }

// NodeRef is the PPanel server and protocol a v2board node became.
type NodeRef struct {
	Server   int64  `json:"server"`
	Protocol string `json:"protocol"`
}

// Levels of an Issue.
const (
	Block = "block" // import refuses
	Warn  = "warn"
	Info  = "info"
)

// Issue is something the operator must know. IDs never hold personal data.
type Issue struct {
	Level      string   `json:"level"`
	Code       string   `json:"code"`
	Message    string   `json:"message"`
	IDs        []string `json:"ids,omitempty"`
	Count      int64    `json:"count"`
	Acceptable bool     `json:"acceptable,omitempty"` // a blocker the config may accept
	Accepted   bool     `json:"accepted,omitempty"`
}

// Result is everything import writes.
type Result struct {
	Tables   []*Table
	Settings []Setting
	Email    *Email             // nil: leave PPanel's mail settings alone
	Nodes    map[string]NodeRef // by "vmess:3", as nodes identify themselves
	Issues   []Issue
	// Dedicated are the hidden plans: id -> source plan (0: none).
	Dedicated map[int64]int64
}

// Blocked reports whether a blocker was not accepted.
func (r *Result) Blocked() bool {
	return slices.ContainsFunc(r.Issues, func(i Issue) bool { return i.Level == Block && !i.Accepted })
}

type issueGroup struct {
	code, level string
	acceptable  bool
}

type converter struct {
	d     *v2b.Data
	cfg   *conf.Config
	site  conf.Site
	now   time.Time
	loc   *time.Location
	out   *Result
	order []*Issue
	found map[issueGroup]*Issue

	users   map[int64]v2b.Row
	plans   map[int64]v2b.Row
	pricing map[int64]*Pricing
	plan    map[int64]int64 // user -> PPanel plan
	groups  map[int64]bool
}

// Run converts d as of now. The result is complete even when it is blocked,
// so that inspect can report everything at once.
func Run(d *v2b.Data, cfg *conf.Config, site conf.Site, now time.Time) *Result {
	c := &converter{d: d, cfg: cfg, site: site, now: now, loc: cfg.Location(), found: map[issueGroup]*Issue{},
		out:   &Result{Nodes: map[string]NodeRef{}, Dedicated: map[int64]int64{}},
		users: map[int64]v2b.Row{}, plans: map[int64]v2b.Row{}, pricing: map[int64]*Pricing{}, plan: map[int64]int64{}, groups: map[int64]bool{}}
	for _, r := range d.T("v2_user").All() {
		c.users[r.ID()] = r
	}
	for _, r := range d.T("v2_plan").All() {
		c.plans[r.ID()] = r
	}
	for _, r := range d.T("v2_server_group").All() {
		c.groups[r.ID()] = true
	}
	c.convertUsers()
	c.convertPlans()
	c.convertSubscriptions()
	c.convertOrders()
	c.convertCoupons()
	c.convertTickets()
	c.convertDocuments()
	c.convertNodes()
	c.convertPayments()
	c.convertSettings()
	c.reportLost()
	for _, is := range c.order {
		is.Count = max(is.Count, int64(len(is.IDs)))
		if is.Level == Block && is.Acceptable {
			is.Accepted = cfg.Accepted(is.Code, "")
			if !is.Accepted && len(is.IDs) > 0 {
				is.Accepted = !slices.ContainsFunc(is.IDs, func(id string) bool { return !cfg.Accepted(is.Code, strings.Fields(id)[0]) })
			}
		}
		c.out.Issues = append(c.out.Issues, *is)
	}
	return c.out
}

func (c *converter) issue(level string, acceptable bool, code, id, msg string) *Issue {
	group := issueGroup{code: code, level: level, acceptable: acceptable}
	is := c.found[group]
	if is == nil {
		is = &Issue{Level: level, Code: code, Message: msg, Acceptable: acceptable}
		c.found[group] = is
		c.order = append(c.order, is)
	}
	if id != "" && !slices.Contains(is.IDs, id) {
		is.IDs = append(is.IDs, id)
	}
	return is
}

// block must be fixed in v2board or in the configuration.
func (c *converter) block(code, id, msg string) { c.issue(Block, false, code, id, msg) }

// ask must be fixed or accepted.
func (c *converter) ask(code, id, msg string)  { c.issue(Block, true, code, id, msg) }
func (c *converter) warn(code, id, msg string) { c.issue(Warn, false, code, id, msg) }

func (c *converter) count(level, code, msg string, n int64) {
	if n > 0 {
		c.issue(level, false, code, "", msg).Count += n
	}
}

func (c *converter) table(name string, cols ...string) *Table {
	t := &Table{Name: name, Cols: cols}
	c.out.Tables = append(c.out.Tables, t)
	return t
}

func (c *converter) time(unix int64) string {
	return time.Unix(unix, 0).In(c.loc).Format("2006-01-02 15:04:05")
}

func (c *converter) day(t time.Time) string {
	t = t.In(c.loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, c.loc).Format("2006-01-02 15:04:05")
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// inTerm: v2board serves the user's term at now.
func (c *converter) inTerm(u v2b.Row) bool {
	return u.Null("expired_at") || u.Int("expired_at") > c.now.Unix()
}

// clip cuts s to n characters, the unit of a varchar.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func runes(s string) int { return len([]rune(s)) }

// fold approximates what utf8mb4_general_ci treats as equal: letter case and
// trailing spaces.
func fold(s string) string { return strings.ToLower(strings.TrimRight(s, " ")) }
