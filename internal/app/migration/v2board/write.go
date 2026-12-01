package v2board

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/convert"
	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
)

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// mustBeEmpty are the tables a fresh PPanel has no rows in.
var mustBeEmpty = []string{"user_subscribe", "subscribe", "order", "coupon", "ticket", "ticket_follow", "document", "announcement", "servers", "nodes", "user_device", "traffic_log", "withdrawals"}

// CheckEmpty refuses a database with anything but PPanel's own initial rows.
// It reports whether the initial administrator is there.
func CheckEmpty(ctx context.Context, q querier) (admin bool, err error) {
	var full []string
	for _, n := range mustBeEmpty {
		c, err := Count(ctx, q, n)
		if err != nil {
			return false, err
		}
		if c > 0 {
			full = append(full, fmt.Sprintf("%s(%d)", n, c))
		}
	}
	users, err := v2b.Read(ctx, q, "user", []string{"id", "is_admin"})
	if err != nil {
		return false, err
	}
	if users.Len() > 1 || users.Len() == 1 && users.Row(0).Int("is_admin") != 1 {
		full = append(full, fmt.Sprintf("user(%d)", users.Len()))
	}
	for _, n := range []string{"user_auth_methods", "user_wallet"} {
		c, err := Count(ctx, q, n)
		if err != nil {
			return false, err
		}
		if c > int64(users.Len()) {
			full = append(full, fmt.Sprintf("%s(%d)", n, c))
		}
	}
	pay, err := v2b.Read(ctx, q, "payment", []string{"id"})
	if err != nil {
		return false, err
	}
	for _, r := range pay.All() {
		if r.ID() > 0 {
			full = append(full, "payment")
			break
		}
	}
	if len(full) > 0 {
		return false, fmt.Errorf("拒绝：目标库不是空的 PPanel 库，这些表已有数据: %s", strings.Join(full, " "))
	}
	return users.Len() == 1, nil
}

// Count is the table's number of rows.
func Count(ctx context.Context, q querier, table string) (int64, error) {
	rows, err := q.QueryContext(ctx, "SELECT COUNT(*) FROM `"+table+"`")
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

func checkColumns(ctx context.Context, q querier, res *convert.Result) error {
	have, err := v2b.Columns(ctx, q)
	if err != nil {
		return err
	}
	for _, t := range res.Tables {
		for _, c := range t.Cols {
			if !slices.Contains(have[t.Name], c) {
				return fmt.Errorf("目标库 %s 没有列 %s：不是 PPanel v2.0.0 的结构", t.Name, c)
			}
		}
	}
	return nil
}

// writeImport uses the caller's transaction, including verification and the completion record.
func writeImport(ctx context.Context, tx *sql.Tx, res *convert.Result) error {
	admin, err := CheckEmpty(ctx, tx)
	if err != nil {
		return err
	}
	if admin {
		return errors.New("existing PPanel administrator prevents legacy import")
	}
	if err := checkColumns(ctx, tx, res); err != nil {
		return err
	}
	for _, table := range res.Tables {
		if err := insert(ctx, tx, table.Name, table.Cols, table.Rows); err != nil {
			return fmt.Errorf("import %s: %w", table.Name, redact(err))
		}
	}
	return settings(ctx, tx, res)
}

// MySQL errors can embed a whole value or a duplicate credential. Retain the
// server error number for diagnosis without echoing any imported row.
func redact(err error) error {
	var dbErr *mysql.MySQLError
	if errors.As(err, &dbErr) {
		return fmt.Errorf("MySQL error %d", dbErr.Number)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errors.New("database write failed")
}

func settings(ctx context.Context, tx *sql.Tx, res *convert.Result) error {
	have, err := v2b.Read(ctx, tx, "system", []string{"id", "category", "key", "value"})
	if err != nil {
		return err
	}
	stored := map[string]string{}
	for _, r := range have.All() {
		stored[r.Str("category")+"."+r.Str("key")] = r.Str("value")
	}
	all := slices.Clone(res.Settings)
	if v, ok := stored["server.NodeSecret"]; ok && v == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		all = append(all, convert.Setting{Category: "server", Key: "NodeSecret", Value: hex.EncodeToString(b)})
	}
	for _, s := range all {
		if _, ok := stored[s.Category+"."+s.Key]; !ok {
			return fmt.Errorf("目标库没有设置 %s.%s：不是 PPanel v2.0.0", s.Category, s.Key)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE `system` SET `value`=? WHERE `category`=? AND `key`=?", s.Value, s.Category, s.Key); err != nil {
			return fmt.Errorf("设置 %s.%s: %w", s.Category, s.Key, redact(err))
		}
	}
	if res.Email == nil {
		return nil
	}
	methods, err := v2b.Read(ctx, tx, "auth_method", []string{"id", "method", "config"})
	if err != nil {
		return err
	}
	for _, r := range methods.All() {
		if r.Str("method") != "email" {
			continue
		}
		cfg := map[string]any{}
		if err := json.Unmarshal([]byte(r.Str("config")), &cfg); err != nil {
			return errors.New("目标库 auth_method 的 email 配置不是 JSON")
		}
		for k, v := range res.Email.Config {
			cfg[k] = v
		}
		b, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE `auth_method` SET `config`=?,`enabled`=? WHERE `method`=?", string(b), 1, "email")
		if err != nil {
			err = fmt.Errorf("邮件设置: %w", redact(err))
		}
		return err
	}
	return errors.New("目标库 auth_method 没有 email 这一行：不是 PPanel v2.0.0")
}

const (
	maxPlaceholders = 60000
	maxBytes        = 1 << 20 // well below any server's max_allowed_packet
)

// insert writes rows in batches.
func insert(ctx context.Context, q querier, table string, cols []string, rows [][]any) error {
	head := "INSERT INTO `" + table + "` (`" + strings.Join(cols, "`,`") + "`) VALUES "
	one := "(" + strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",") + ")"
	for i := 0; i < len(rows); {
		var args []any
		var b strings.Builder
		b.WriteString(head)
		size := 0
		for n := 0; i < len(rows) && n < 500 && len(args)+len(cols) <= maxPlaceholders && size < maxBytes; n++ {
			if n > 0 {
				b.WriteByte(',')
			}
			b.WriteString(one)
			for _, v := range rows[i] {
				switch x := v.(type) {
				case string:
					size += len(x)
				case []byte:
					size += len(x)
				}
				size += 12
			}
			args = append(args, rows[i]...)
			i++
		}
		if _, err := q.ExecContext(ctx, b.String(), args...); err != nil {
			return err
		}
	}
	return nil
}
