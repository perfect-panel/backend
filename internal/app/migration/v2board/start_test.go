package v2board

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/perfect-panel/backend/internal/app/migration/schema"
	"github.com/perfect-panel/backend/internal/config"
	"github.com/perfect-panel/backend/pkg/logger/logtest"
)

const testToken = "0123456789abcdef0123456789abcdef"
const testUUID = "1819c384-627c-41cd-8071-538789098e01"

// These CI logins only create a uniquely named test database. Never migrate
// the database named in the environment.
func database(t *testing.T, dsn string) (*sql.DB, func() error) {
	t.Helper()
	params, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	params.ParseTime = false
	params.MultiStatements = true
	open := func() *sql.DB {
		connector, e := mysql.NewConnector(params)
		if e != nil {
			t.Fatal(e)
		}
		pool := sql.OpenDB(connector)
		t.Cleanup(func() { _ = pool.Close() })
		return pool
	}
	root := open()
	var nonce [8]byte
	rand.Read(nonce[:])
	name := "ppanel_legacy_test_" + hex.EncodeToString(nonce[:])
	if _, err = root.Exec("CREATE DATABASE " + name + " CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, e := root.Exec("DROP DATABASE " + name); e != nil {
			t.Error(e)
		}
	})
	params.DBName = name
	db := open()
	return db, func() error { return schema.Up("mysql", params.FormatDSN()) }
}

func testImport(t *testing.T, dsn, fixture string) {
	db, migrate := database(t, dsn)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	ddl, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	exec(string(ddl))
	exec("INSERT INTO v2_plan (id,group_id,transfer_enable,name,month_price,reset_price,`show`,created_at,updated_at) VALUES (1,1,10,'monthly',1000,100,1,1600000000,1600000000)")
	exec("INSERT INTO v2_user (id,email,password,is_admin,token,uuid,group_id,plan_id,transfer_enable,expired_at,created_at,updated_at,balance) VALUES (17,?,?,?,?,?,1,1,10737418240,NULL,1600000000,1600000000,1042)", "admin@example.test", "$2y$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234", 1, testToken, testUUID)
	var c config.Config
	c.Legacy.Mode = "v2board"
	c.AppLocation = "UTC"
	path := filepath.Join(t.TempDir(), "v2board.json")
	c.Legacy.V2Board.SettingsFile = path
	if err := os.WriteFile(path, []byte(`{"app_url":"https://panel.example","subscribe_url":"https://s.example","subscribe_path":"api/v1/client/subscribe","server_token":"test-node-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var ordinary config.Config
	if _, err := prepare(ctx, db, ordinary, func() error { t.Fatal("native migration ran before legacy preflight"); return nil }); err == nil {
		t.Fatal("ordinary startup accepted the untouched source")
	}
	// A colliding old plugin table must survive even the very first DDL.
	exec("CREATE TABLE user (plugin_data INT)")
	if _, err := prepare(ctx, db, c, migrate); err == nil || !strings.Contains(err.Error(), "already contains") {
		t.Fatalf("collision: %v", err)
	}
	exec("DROP TABLE user")
	boom := errors.New("interrupted after journal creation")
	if _, err := prepare(ctx, db, c, func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("interruption: %v", err)
	}
	if _, err := prepare(ctx, db, ordinary, migrate); err == nil {
		t.Fatal("normal startup accepted incomplete import")
	}
	exec("ALTER TABLE v2_user ADD COLUMN plugin_setting INT")
	if _, err := prepare(ctx, db, c, migrate); err == nil || !strings.Contains(err.Error(), "source schema changed") {
		t.Fatalf("continued an import with a different source schema: %v", err)
	}
	exec("ALTER TABLE v2_user DROP COLUMN plugin_setting")
	// Fail the data transaction after native tables have been created.
	first := func() error {
		if e := migrate(); e != nil {
			return e
		}
		_, e := db.Exec("CREATE TRIGGER refuse_wallet BEFORE INSERT ON user_wallet FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test rollback'")
		return e
	}
	if _, err := prepare(ctx, db, c, first); err == nil {
		t.Fatal("import ignored a write failure")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM user").Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial users after rollback: %d %v", count, err)
	}
	exec("DROP TRIGGER refuse_wallet")
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, e := prepare(ctx, db, c, migrate)
			if e != nil {
				t.Error(e)
				return
			}
			if m.SubscribePath != "/api/v1/client/subscribe" || m.Settings.SubURL != "https://s.example/api/v1/client/subscribe?token=" {
				t.Error("incorrect legacy subscription address")
			}
		}()
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	var token, uuid string
	var balance int
	if err := db.QueryRow("SELECT token,uuid,balance FROM v2_user WHERE id=17").Scan(&token, &uuid, &balance); err != nil || token != testToken || uuid != testUUID || balance != 1042 {
		t.Fatalf("source changed: %v", err)
	}
	if err := db.QueryRow("SELECT token,uuid FROM user_subscribe WHERE user_id=17").Scan(&token, &uuid); err != nil || token != testToken || uuid != testUUID {
		t.Fatalf("lost subscription credentials: %v", err)
	}
	exec("UPDATE user_wallet SET balance=balance+9 WHERE user_id=17")
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = prepare(ctx, db, c, func() error { return errors.New("reimported") }); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT balance FROM user_wallet WHERE user_id=17").Scan(&balance); err != nil || balance != 1051 {
		t.Fatalf("wallet overwritten: %d %v", balance, err)
	}
	if m, err := prepare(ctx, db, ordinary, migrate); err != nil || m != nil {
		t.Fatalf("disabling legacy after import: %v", err)
	}
}

func TestSameDatabaseImport(t *testing.T) {
	logtest.Discard(t)
	for _, env := range []string{"PPANEL_LTS_TEST_MYSQL_DSN", "PPANEL_LTS_TEST_MARIADB_DSN"} {
		t.Run(env, func(t *testing.T) {
			dsn := os.Getenv(env)
			if dsn == "" {
				t.Skip("set " + env + " to run the isolated legacy import")
			}
			for _, name := range []string{"v2board_1.7.4.sql", "v2board_wyx2685.sql"} {
				t.Run(name, func(t *testing.T) { testImport(t, dsn, name) })
			}
		})
	}
}

func TestLegacyDriverValidation(t *testing.T) {
	var c config.Config
	c.Database.Driver = "postgres"
	for _, mode := range []string{"v2board", "unknown"} {
		c.Legacy.Mode = mode
		if _, err := Prepare(context.Background(), c); err == nil {
			t.Fatal(mode)
		}
	}
	c.Legacy.Mode = ""
	if m, err := Prepare(t.Context(), c); m != nil || err != nil {
		t.Fatal(err)
	}
}
