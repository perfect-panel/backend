// Package v2b reads a v2board database. It only issues single-table SELECTs
// in one read-only snapshot and never writes.
package v2b

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Table is one table in memory. Columns the fork does not have read as NULL.
type Table struct {
	Name string
	cols map[string]int
	rows [][]sql.NullString
}

// Len is the number of columns; 0 for the zero Row.
func (r Row) Len() int { return len(r.v) }

// Row is one row of a Table.
type Row struct {
	t *Table
	v []sql.NullString
}

func (t *Table) Len() int {
	if t == nil {
		return 0
	}
	return len(t.rows)
}

func (t *Table) Row(i int) Row { return Row{t, t.rows[i]} }

// All yields every row in id order.
func (t *Table) All() []Row {
	if t == nil {
		return nil
	}
	out := make([]Row, len(t.rows))
	for i := range t.rows {
		out[i] = Row{t, t.rows[i]}
	}
	return out
}

func (t *Table) HasCol(c string) bool { _, ok := t.cols[c]; return ok }

// Null reports whether the column is NULL or missing.
func (r Row) Null(c string) bool {
	i, ok := r.t.cols[c]
	return !ok || !r.v[i].Valid
}

func (r Row) Str(c string) string {
	if i, ok := r.t.cols[c]; ok {
		return r.v[i].String
	}
	return ""
}

func (r Row) Int(c string) int64 {
	s := r.Str(c)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return int64(f)
}

func (r Row) ID() int64 { return r.Int("id") }

// Data is the part of v2board the migration reads.
type Data struct {
	Fingerprint string
	DBVersion   string
	Fork        string
	Tables      map[string]*Table
	// OtherNodes are v2_server_* node tables this program does not know, with
	// their row counts.
	OtherNodes map[string]int64
	// Counts are row counts of tables that are only reported.
	Counts map[string]int64
}

func (d *Data) T(name string) *Table { return d.Tables[name] }

// NodeTables are the node tables by v2board node type, in the order ids are
// assigned.
var NodeTables = []string{"v2node", "vless", "vmess", "trojan", "shadowsocks", "hysteria", "tuic", "anytls"}

var want = map[string]struct {
	required bool
	need     []string
	opt      []string
}{
	"v2_user": {true, []string{"id", "email", "password", "balance", "commission_balance", "u", "d", "transfer_enable", "banned", "is_admin", "uuid", "group_id", "plan_id", "token", "expired_at", "created_at", "updated_at"},
		[]string{"invite_user_id", "telegram_id", "password_algo", "password_salt", "discount", "commission_type", "commission_rate", "device_limit", "speed_limit", "is_staff", "auto_renewal", "remind_expire", "remind_traffic", "remarks"}},
	"v2_plan": {true, []string{"id", "group_id", "transfer_enable", "name", "show", "renew", "content", "month_price", "quarter_price", "half_year_price", "year_price", "onetime_price", "created_at", "updated_at"},
		[]string{"device_limit", "speed_limit", "sort", "two_year_price", "three_year_price", "reset_price", "reset_traffic_method", "capacity_limit"}},
	"v2_order": {true, []string{"id", "user_id", "plan_id", "type", "period", "trade_no", "total_amount", "status", "commission_status", "commission_balance", "created_at", "updated_at"},
		[]string{"invite_user_id", "coupon_id", "payment_id", "callback_no", "handling_amount", "discount_amount", "surplus_amount", "refund_amount", "balance_amount", "actual_commission_balance"}},
	"v2_invite_code":        {true, []string{"id", "user_id", "code", "status"}, nil},
	"v2_server_group":       {true, []string{"id", "name"}, nil},
	"v2_coupon":             {true, []string{"id", "code", "name", "type", "value", "show", "started_at", "ended_at", "created_at", "updated_at"}, []string{"limit_use", "limit_use_with_user", "limit_plan_ids", "limit_period"}},
	"v2_ticket":             {true, []string{"id", "user_id", "subject", "status", "reply_status", "created_at", "updated_at"}, []string{"level"}},
	"v2_ticket_message":     {true, []string{"id", "user_id", "ticket_id", "message", "created_at"}, nil},
	"v2_knowledge":          {true, []string{"id", "category", "title", "body", "show", "created_at", "updated_at"}, []string{"language", "sort"}},
	"v2_notice":             {true, []string{"id", "title", "content", "show", "created_at", "updated_at"}, []string{"tags", "img_url"}},
	"v2_payment":            {true, []string{"id", "uuid", "payment", "name", "config"}, []string{"icon", "notify_domain", "handling_fee_fixed", "handling_fee_percent", "enable", "sort"}},
	"v2_giftcard":           {false, []string{"id"}, []string{"limit_use", "ended_at"}},
	"v2_server_route":       {false, []string{"id"}, []string{"action"}},
	"v2_server_v2node":      {false, nodeNeed, []string{"route_id", "parent_id", "listen_ip", "sort", "protocol", "tls", "tls_settings", "flow", "network", "network_settings", "trusted_x_forwarded_for", "encryption", "encryption_settings", "disable_sni", "udp_relay_mode", "zero_rtt_handshake", "congestion_control", "cipher", "up_mbps", "down_mbps", "obfs", "obfs_password", "padding_scheme"}},
	"v2_server_vless":       {false, nodeNeed, []string{"route_id", "parent_id", "sort", "tls", "tls_settings", "flow", "network", "network_settings", "encryption", "encryption_settings"}},
	"v2_server_vmess":       {false, nodeNeed, []string{"route_id", "parent_id", "sort", "tls", "network", "rules", "networkSettings", "tlsSettings", "ruleSettings", "dnsSettings"}},
	"v2_server_trojan":      {false, nodeNeed, []string{"route_id", "parent_id", "sort", "network", "network_settings", "allow_insecure", "server_name"}},
	"v2_server_shadowsocks": {false, nodeNeed, []string{"route_id", "parent_id", "sort", "cipher", "obfs", "obfs_settings"}},
	"v2_server_hysteria":    {false, nodeNeed, []string{"route_id", "parent_id", "sort", "version", "up_mbps", "down_mbps", "obfs", "obfs_password", "server_name", "insecure"}},
	"v2_server_tuic":        {false, nodeNeed, []string{"route_id", "parent_id", "sort", "server_name", "insecure", "disable_sni", "udp_relay_mode", "zero_rtt_handshake", "congestion_control"}},
	"v2_server_anytls":      {false, nodeNeed, []string{"route_id", "parent_id", "sort", "server_name", "insecure", "padding_scheme"}},
}

var nodeNeed = []string{"id", "group_id", "name", "host", "port", "server_port", "rate", "show", "created_at", "updated_at"}

// countOnly tables are reported but not read.
var countOnly = []string{"v2_commission_log", "v2_stat_user", "v2_stat_server", "v2_server_log", "v2_log", "v2_mail_log"}

// NewTable builds a Table, for tests.
func NewTable(name string, cols []string, rows [][]sql.NullString) *Table {
	t := &Table{Name: name, cols: map[string]int{}, rows: rows}
	for i, c := range cols {
		t.cols[c] = i
	}
	return t
}

// Load reads v2board in one read-only snapshot.
func Load(ctx context.Context, db interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}) (*Data, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	d := &Data{Tables: map[string]*Table{}, OtherNodes: map[string]int64{}, Counts: map[string]int64{}}
	if err := tx.QueryRowContext(ctx, "SELECT VERSION()").Scan(&d.DBVersion); err != nil {
		return nil, err
	}
	cols, err := Columns(ctx, tx)
	if err != nil {
		return nil, err
	}
	d.Fingerprint = sourceFingerprint(cols)
	if d.Fork, err = fork(cols); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(want))
	for n := range want {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		w := want[n]
		have, ok := cols[n]
		if !ok {
			if w.required {
				return nil, fmt.Errorf("源库没有表 %s：不是受支持的 v2board", n)
			}
			continue
		}
		var sel []string
		for _, c := range w.need {
			if !slices.Contains(have, c) {
				return nil, fmt.Errorf("源库 %s 没有列 %s：不是受支持的 v2board 结构", n, c)
			}
			sel = append(sel, c)
		}
		for _, c := range w.opt {
			if slices.Contains(have, c) {
				sel = append(sel, c)
			}
		}
		if d.Tables[n], err = read(ctx, tx, n, sel); err != nil {
			return nil, fmt.Errorf("读取 %s: %w", n, err)
		}
	}
	known := map[string]bool{"v2_server_group": true, "v2_server_route": true, "v2_server_log": true, "v2_server_stat": true}
	for _, n := range NodeTables {
		known["v2_server_"+n] = true
	}
	for n := range cols {
		if strings.HasPrefix(n, "v2_server") && !known[n] {
			if d.OtherNodes[n], err = count(ctx, tx, n); err != nil {
				return nil, err
			}
		}
	}
	for _, n := range countOnly {
		if _, ok := cols[n]; ok {
			if d.Counts[n], err = count(ctx, tx, n); err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}

func sourceFingerprint(cols map[string][]string) string {
	var sourceNames []string
	for n := range cols {
		if strings.HasPrefix(n, "v2_") {
			sourceNames = append(sourceNames, n)
		}
	}
	slices.Sort(sourceNames)
	h := sha256.New()
	for _, n := range sourceNames {
		_, _ = fmt.Fprintf(h, "%q:%q\n", n, cols[n])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func fork(cols map[string][]string) (string, error) {
	u, ok := cols["v2_user"]
	switch {
	case !ok:
		return "", errors.New("源库没有 v2_user 表：不是 v2board 数据库")
	case cols["v2_server"] != nil, slices.Contains(cols["v2_plan"], "prices"):
		return "", errors.New("这是改过表结构的分支（例如 Xboard：统一的 v2_server 表或 v2_plan.prices），不支持")
	case slices.Contains(u, "auto_renewal") && cols["v2_server_v2node"] != nil:
		return "wyx2685（含 v2node）", nil
	case slices.Contains(u, "device_limit"):
		return "wyx2685（较早版本）", nil
	}
	return "原版 v2board 1.7.x", nil
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Columns are the tables of the current database with their columns.
func Columns(ctx context.Context, q querier) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT table_name,column_name FROM information_schema.columns WHERE table_schema=DATABASE() ORDER BY table_name,ordinal_position")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			return nil, err
		}
		out[t] = append(out[t], c)
	}
	return out, rows.Err()
}

func count(ctx context.Context, q querier, table string) (int64, error) {
	rows, err := q.QueryContext(ctx, "SELECT COUNT(*) FROM `"+strings.ReplaceAll(table, "`", "``")+"`")
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var n int64
	for rows.Next() {
		if err := rows.Scan(&n); err != nil {
			return 0, err
		}
	}
	return n, rows.Err()
}

// Read is SELECT cols FROM table ORDER BY the first column, as text.
func Read(ctx context.Context, q querier, table string, cols []string) (*Table, error) {
	return read(ctx, q, table, cols)
}

func read(ctx context.Context, q querier, table string, cols []string) (*Table, error) {
	rows, err := q.QueryContext(ctx, "SELECT `"+strings.Join(cols, "`,`")+"` FROM `"+strings.ReplaceAll(table, "`", "``")+"` ORDER BY `"+cols[0]+"`")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	t := NewTable(table, cols, nil)
	for rows.Next() {
		v := make([]sql.NullString, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		if err := rows.Scan(p...); err != nil {
			return nil, err
		}
		t.rows = append(t.rows, v)
	}
	return t, rows.Err()
}
