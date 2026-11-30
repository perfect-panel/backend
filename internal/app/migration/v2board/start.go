// Package v2board imports the old site once, before PPanel starts any service.
package v2board

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	migrate "github.com/golang-migrate/migrate/v4"
	"github.com/perfect-panel/backend/internal/app/migration/schema"
	"github.com/perfect-panel/backend/internal/app/migration/v2board/convert"
	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
	"github.com/perfect-panel/backend/internal/app/migration/v2board/verify"
	"github.com/perfect-panel/backend/internal/config"
	conf "github.com/perfect-panel/backend/internal/infra/v2boardcfg"
	"github.com/perfect-panel/backend/internal/transport/http/routes"
	compat "github.com/perfect-panel/backend/internal/transport/http/v2board"
	"github.com/perfect-panel/backend/pkg/logger"
	"github.com/perfect-panel/backend/pkg/orm"
)

const journal = "ppanel_legacy_v2board"
const journalOwner = "PPanel legacy v2board import v1"

// Prepare runs before the service group starts. Completed imports only read
// the manifest. A normal boot refuses to serve an interrupted legacy import.
func Prepare(ctx context.Context, c config.Config) (*compat.Manifest, error) {
	mode := c.Legacy.Mode
	if mode != "" && mode != "v2board" {
		return nil, fmt.Errorf("unknown Legacy.Mode %q", mode)
	}
	mc := orm.Mysql{Config: c.DatabaseConfig()}
	if mc.Driver() != orm.DriverMySQL {
		if mode != "" {
			return nil, errors.New("Legacy.Mode v2board requires Database.Driver mysql")
		}
		return nil, nil
	}
	dsn, err := mysql.ParseDSN(mc.Dsn())
	if err != nil {
		return nil, errors.New("invalid legacy database connection settings")
	}
	// Read timestamps as SQL strings in the old site's time zone for the verifier.
	dsn.ParseTime = false
	connector, err := mysql.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	defer func() { _ = db.Close() }()
	return prepare(ctx, db, c, func() error { return schema.Up(mc.Driver(), mc.MigrationDsn()) })
}

func prepare(ctx context.Context, db *sql.DB, c config.Config, migrateSchema func() error) (*compat.Manifest, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if c.Legacy.Mode == "" {
		// During a mixed-mode rollout the first legacy instance may still
		// be inspecting the source and not have created its journal yet.
		// Do not let a normal instance run native DDL on that fresh source.
		var owned, sourceTables, native int
		const detect = `SELECT COUNT(CASE WHEN table_name=? AND table_comment=? THEN 1 END),
                COUNT(CASE WHEN table_name IN ('v2_user','v2_plan') THEN 1 END),
                COUNT(CASE WHEN table_name='schema_migrations' THEN 1 END)
            FROM information_schema.tables WHERE table_schema=DATABASE()
            AND table_name IN (?, 'v2_user','v2_plan','schema_migrations')`
		if err := conn.QueryRowContext(ctx, detect, journal, journalOwner, journal).Scan(&owned, &sourceTables, &native); err != nil {
			return nil, err
		}
		if owned == 0 {
			if sourceTables == 2 && native == 0 {
				return nil, errors.New("V2Board source detected; configure Legacy.Mode=v2board before first startup")
			}
			return nil, nil
		}
	}
	// This connection owns the named lock through the source snapshot, target
	// transaction and journal commit. Server-side session termination releases it.
	const lockName = "CONCAT('ppanel.v2board.', LEFT(SHA2(LOWER(DATABASE()),256),48))"
	for {
		var locked int
		if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK("+lockName+",5)").Scan(&locked); err != nil {
			return nil, err
		}
		if locked == 1 {
			break
		}
	}
	defer func() {
		release, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(release, "DO RELEASE_LOCK("+lockName+")")
	}()
	return loadOrImport(ctx, conn, c, migrateSchema)
}

func loadOrImport(ctx context.Context, conn *sql.Conn, c config.Config, migrateSchema func() error) (*compat.Manifest, error) {
	var comment string
	err := conn.QueryRowContext(ctx, "SELECT table_comment FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?", journal).Scan(&comment)
	hasJournal := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var fingerprint string
	if hasJournal {
		if comment != journalOwner {
			return nil, errors.New("existing table conflicts with the legacy import journal")
		}
		var state string
		var payload []byte
		err = conn.QueryRowContext(ctx, "SELECT phase, manifest, source_fingerprint FROM ppanel_legacy_v2board WHERE id=1").Scan(&state, &payload, &fingerprint)
		switch {
		case errors.Is(err, sql.ErrNoRows): // DDL committed before the first journal row.
			hasJournal = false
		case err != nil:
			return nil, err
		case state == "complete":
			if c.Legacy.Mode == "" {
				return nil, nil
			}
			var m compat.Manifest
			if err := json.Unmarshal(payload, &m); err != nil {
				return nil, fmt.Errorf("read legacy manifest: %w", err)
			}
			if err := m.Validate(); err != nil {
				return nil, err
			}
			return &m, routes.ValidateLegacyPath(m.SubscribePath)
		case state != "preparing":
			return nil, errors.New("unknown legacy import phase")
		}
	}
	if c.Legacy.Mode == "" {
		return nil, errors.New("unfinished V2Board import detected; configure Legacy.Mode=v2board before starting")
	}
	return firstImport(ctx, conn, c, migrateSchema, hasJournal, fingerprint)
}

func firstImport(ctx context.Context, conn *sql.Conn, c config.Config, migrateSchema func() error, hasJournal bool, fingerprint string) (*compat.Manifest, error) {
	var err error
	opts := c.Legacy.V2Board
	opts.Timezone = c.AppLocation
	if err := opts.Finish(); err != nil {
		return nil, err
	}
	var site conf.Site
	if strings.EqualFold(filepath.Ext(opts.SettingsFile), ".json") {
		site, err = conf.LoadSite("", opts.SettingsFile)
	} else {
		site, err = conf.LoadSite(opts.SettingsFile, "")
	}
	if err != nil {
		return nil, err
	}
	src, err := v2b.Load(ctx, conn)
	if err != nil {
		return nil, err
	}
	if hasJournal && fingerprint != src.Fingerprint {
		return nil, errors.New("legacy source schema changed after import preparation")
	}
	at := time.Now().In(opts.Location()).Truncate(time.Second)
	result := convert.Run(src, &opts, site, at)
	if err := checkIssues(result); err != nil {
		return nil, err
	}
	manifest := compat.Manifest{Timezone: opts.Timezone, SubscribePath: site.SubscribePath(), Settings: compat.FromSite(site), Nodes: make(map[string]compat.NodeRef, len(result.Nodes))}
	for key, n := range result.Nodes {
		manifest.Nodes[key] = compat.NodeRef(n)
	}
	if token := site.Str("server_token", ""); token != "" {
		digest := sha256.Sum256([]byte(token))
		manifest.TokenHash = hex.EncodeToString(digest[:])
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	if err := routes.ValidateLegacyPath(manifest.SubscribePath); err != nil {
		return nil, err
	}
	if !hasJournal {
		if err := checkCollisions(ctx, conn); err != nil {
			return nil, err
		}
		_, err = conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS ppanel_legacy_v2board (id TINYINT PRIMARY KEY, phase VARCHAR(16) NOT NULL, source_variant VARCHAR(64) NOT NULL, source_fingerprint CHAR(64) NOT NULL, imported_at BIGINT, verified_checks INT, accepted LONGTEXT, manifest LONGTEXT) ENGINE=InnoDB COMMENT='"+journalOwner+"'")
		if err != nil {
			return nil, err
		}
		if _, err = conn.ExecContext(ctx, "INSERT INTO ppanel_legacy_v2board (id,phase,source_variant,source_fingerprint) VALUES (1,'preparing',?,?)", src.Fork, src.Fingerprint); err != nil {
			return nil, err
		}
	}
	if err := migrateSchema(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return nil, fmt.Errorf("prepare native schema: %w", err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := writeImport(ctx, tx, result); err != nil {
		return nil, err
	}
	checks, err := verify.Run(ctx, src, tx, &opts, site, at)
	if err != nil {
		return nil, err
	}
	if failed := verify.Failed(checks); len(failed) > 0 {
		names := make([]string, 0, len(failed))
		for _, f := range failed {
			names = append(names, f.Name)
		}
		return nil, fmt.Errorf("legacy verification failed: %s", strings.Join(names, ", "))
	}
	data, err := json.Marshal(&manifest)
	if err != nil {
		return nil, err
	}
	accepted, err := json.Marshal(opts.Accept)
	if err != nil {
		return nil, err
	}
	change, err := tx.ExecContext(ctx, "UPDATE ppanel_legacy_v2board SET phase='complete',imported_at=?,verified_checks=?,accepted=?,manifest=? WHERE id=1 AND phase='preparing'", at.Unix(), len(checks), accepted, data)
	if err != nil {
		return nil, err
	}
	n, err := change.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, errors.New("import journal changed during verification")
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	logger.Infof("V2Board imported: source %s, %d checks passed", src.Fork, len(checks))
	return &manifest, nil
}

func checkIssues(result *convert.Result) error {
	var blocked []string
	for _, i := range result.Issues {
		if i.Level == convert.Block && !i.Accepted {
			detail := i.Code + ": " + i.Message
			if len(i.IDs) > 0 {
				detail += " (" + strings.Join(i.IDs[:min(10, len(i.IDs))], ", ") + ")"
			}
			blocked = append(blocked, detail)
			continue
		}
		if i.Level != convert.Info {
			logger.Infof("V2Board import: %s (%d)", i.Code, i.Count)
		}
	}
	if len(blocked) > 0 {
		return fmt.Errorf("V2Board import blocked: %s", strings.Join(blocked, "; "))
	}
	return nil
}

func checkCollisions(ctx context.Context, conn *sql.Conn) error {
	owned, err := schema.MySQLTableNames()
	if err != nil {
		return err
	}
	rows, err := conn.QueryContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE()")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var conflicts []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if owned[strings.ToLower(name)] {
			conflicts = append(conflicts, name)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return fmt.Errorf("V2Board database already contains PPanel migration objects: %s", strings.Join(conflicts, ", "))
	}
	return nil
}
