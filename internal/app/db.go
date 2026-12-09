package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/go-sql-driver/mysql"
)

// openDB connects through realm-dbgate, a mutual-TLS tunnel in front of a
// remote MySQL (without the client certificate nobody reaches it), or, with
// db.plain set, straight to MySQL over plain TCP.
func openDB(c *Config) (*sql.DB, error) {
	mc := mysql.NewConfig()
	mc.User = c.DB.User
	mc.Passwd = c.DB.Password
	mc.DBName = c.DB.Name
	mc.ParseTime = true
	mc.Loc = time.UTC
	mc.Timeout = 10 * time.Second
	mc.ReadTimeout = 30 * time.Second
	mc.WriteTimeout = 30 * time.Second
	mc.Collation = "utf8mb4_unicode_ci"
	mc.MultiStatements = false
	mc.Params = map[string]string{"time_zone": "'+00:00'"}
	if c.DB.Plain != "" {
		mc.Net = "tcp"
		mc.Addr = c.DB.Plain
		mc.AllowCleartextPasswords = false
	} else {
		tc, err := gateTLS(c)
		if err != nil {
			return nil, err
		}
		mysql.RegisterDialContext("realmgate", func(ctx context.Context, addr string) (net.Conn, error) {
			d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}, Config: tc}
			return d.DialContext(ctx, "tcp", addr)
		})
		mc.Net = "realmgate"
		mc.Addr = c.DB.Gate
		// The tunnel is TLS; MySQL itself sees a local plaintext connection, so
		// for caching_sha2_password the driver fetches the server's RSA key on
		// the first login (inside the tunnel).
	}
	db, err := sql.Open("mysql", mc.FormatDSN())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxIdleTime(5 * time.Minute)
	db.SetConnMaxLifetime(time.Hour)
	return db, nil
}

func gateTLS(c *Config) (*tls.Config, error) {
	ca, err := os.ReadFile(c.DB.CA)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("db ca: no certificate")
	}
	cert, err := tls.LoadX509KeyPair(c.DB.Cert, c.DB.Key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		RootCAs:      pool,
		Certificates: []tls.Certificate{cert},
		ServerName:   c.DB.GateName,
		MinVersion:   tls.VersionTLS13,
	}, nil
}

var schema = []string{
	`CREATE TABLE IF NOT EXISTS meta (k VARCHAR(64) PRIMARY KEY, v BIGINT NOT NULL)`,
	`INSERT IGNORE INTO meta (k, v) VALUES ('version', 1)`,
	// entry_label: the user's own entry name, <label>.<suffix> (userdns.go).
	// entry_extra: the IPv4-only / IPv6-only names the user asked for, per
	// region ("v4:sg,v6:hk"). meter_*: bought (metered) traffic. grp: the
	// user's group. tg_id: the Telegram account bound to the user
	// (tgbot.go), unique.
	`CREATE TABLE IF NOT EXISTS users (
		id BIGINT AUTO_INCREMENT PRIMARY KEY,
		email VARCHAR(190) NOT NULL UNIQUE,
		pass_hash VARCHAR(100) NOT NULL,
		plan_id INT NULL,
		plan_expires DATETIME NULL,
		disabled TINYINT NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		traffic_base BIGINT UNSIGNED NOT NULL DEFAULT 0,
		traffic_month CHAR(7) NOT NULL DEFAULT '',
		traffic_reset_at DATETIME NULL,
		entry_label VARCHAR(16) NULL,
		entry_extra VARCHAR(255) NOT NULL DEFAULT '',
		meter_bought BIGINT UNSIGNED NOT NULL DEFAULT 0,
		meter_left BIGINT NOT NULL DEFAULT 0,
		meter_mark BIGINT UNSIGNED NOT NULL DEFAULT 0,
		meter_at DATETIME NULL,
		rate_cap_override INT NULL,
		ports_override INT NULL,
		grp INT NOT NULL DEFAULT 1,
		tg_id BIGINT NULL,
		tg_name VARCHAR(64) NOT NULL DEFAULT '',
		UNIQUE INDEX entry_label (entry_label),
		UNIQUE INDEX tg_id (tg_id)
	)`,
	`CREATE TABLE IF NOT EXISTS sessions (
		token_hash CHAR(64) PRIMARY KEY,
		user_id BIGINT NOT NULL,
		expires_at DATETIME NOT NULL,
		created_at DATETIME NOT NULL,
		INDEX (user_id), INDEX (expires_at)
	)`,
	`CREATE TABLE IF NOT EXISTS plans (
		id INT AUTO_INCREMENT PRIMARY KEY,
		name VARCHAR(64) NOT NULL,
		ports INT NOT NULL,
		price_fen INT NOT NULL,
		sort INT NOT NULL DEFAULT 0,
		active TINYINT NOT NULL DEFAULT 1,
		traffic_gb INT NOT NULL DEFAULT 0,
		rate_cap_mbps INT NOT NULL DEFAULT 0,
		reset_fen INT NOT NULL DEFAULT 0,
		metered TINYINT(1) NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE IF NOT EXISTS orders (
		id VARCHAR(32) PRIMARY KEY,
		user_id BIGINT NOT NULL,
		plan_id INT NOT NULL,
		months INT NOT NULL,
		amount_fen INT NOT NULL,
		status VARCHAR(16) NOT NULL,
		pay_type VARCHAR(16) NOT NULL DEFAULT '',
		trade_no VARCHAR(64) NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		paid_at DATETIME NULL,
		kind VARCHAR(8) NOT NULL DEFAULT 'plan',
		gb INT NOT NULL DEFAULT 0,
		usdt_chain VARCHAR(8) NOT NULL DEFAULT '',
		usdt_micro BIGINT NOT NULL DEFAULT 0,
		usdt_rate VARCHAR(16) NOT NULL DEFAULT '',
		usdt_expires DATETIME NULL,
		INDEX (user_id, created_at)
	)`,
	// grp: the group the rule runs in. A rule moved to another group keeps
	// running in its former group (prev_grp, in prev_regions) until
	// prev_until. port_conflict: the port is taken in the new group, so the
	// rule waits; port_slot is the port only for rules that are not waiting,
	// so (grp, port_slot) is unique.
	`CREATE TABLE IF NOT EXISTS rules (
		id BIGINT AUTO_INCREMENT PRIMARY KEY,
		user_id BIGINT NOT NULL,
		port INT NOT NULL,
		target_host VARCHAR(253) NOT NULL,
		target_port INT NOT NULL,
		rate_mbps INT NOT NULL,
		enabled TINYINT NOT NULL DEFAULT 1,
		remark VARCHAR(64) NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		regions VARCHAR(64) NOT NULL DEFAULT 'hk',
		targets VARCHAR(4096) NOT NULL DEFAULT '',
		balance VARCHAR(8) NOT NULL DEFAULT 'rand',
		proxy_protocol TINYINT NOT NULL DEFAULT 0,
		grp INT NOT NULL DEFAULT 1,
		prev_grp INT NOT NULL DEFAULT 0,
		prev_regions VARCHAR(64) NOT NULL DEFAULT '',
		prev_until DATETIME NULL,
		port_conflict TINYINT NOT NULL DEFAULT 0,
		port_slot INT AS (IF(port_conflict=0, port, NULL)) VIRTUAL,
		INDEX (user_id),
		UNIQUE INDEX grp_port (grp, port_slot)
	)`,
	// Entry domains: the region and the group each one serves.
	`CREATE TABLE IF NOT EXISTS domains (
		id INT AUTO_INCREMENT PRIMARY KEY,
		name VARCHAR(253) NOT NULL UNIQUE,
		created_at DATETIME NOT NULL,
		region VARCHAR(16) NOT NULL DEFAULT 'hk',
		grp INT NOT NULL DEFAULT 1
	)`,
	// User groups (groups.go). Group 1 is the default group.
	`CREATE TABLE IF NOT EXISTS user_groups (
		id INT AUTO_INCREMENT PRIMARY KEY,
		name VARCHAR(32) NOT NULL UNIQUE,
		created_at DATETIME NOT NULL
	)`,
	`INSERT IGNORE INTO user_groups (id, name, created_at) VALUES (1, '默认组', UTC_TIMESTAMP())`,
	// The group of each server an admin put in one; the others are in group 1.
	`CREATE TABLE IF NOT EXISTS server_groups (
		server_id VARCHAR(64) PRIMARY KEY,
		grp INT NOT NULL
	)`,
	// Servers an admin took off the entry names (DNS); they keep forwarding.
	`CREATE TABLE IF NOT EXISTS server_dns_off (
		server_id VARCHAR(64) PRIMARY KEY,
		created_at DATETIME NOT NULL
	)`,
	// Servers on their way to another group (servermove.go).
	`CREATE TABLE IF NOT EXISTS server_moves (
		server_id VARCHAR(64) PRIMARY KEY,
		from_grp INT NOT NULL,
		to_grp INT NOT NULL,
		switch_at DATETIME NOT NULL,
		created_at DATETIME NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS server_regions (
		server_id VARCHAR(64) PRIMARY KEY,
		region VARCHAR(16) NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS servers (
		id VARCHAR(64) PRIMARY KEY,
		name VARCHAR(64) NOT NULL,
		ipv4 VARCHAR(45) NOT NULL DEFAULT '',
		ipv6 VARCHAR(45) NOT NULL DEFAULT '',
		last_seen DATETIME NOT NULL,
		created_at DATETIME NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS traffic (
		rule_id BIGINT NOT NULL,
		month CHAR(7) NOT NULL,
		in_bytes BIGINT UNSIGNED NOT NULL DEFAULT 0,
		out_bytes BIGINT UNSIGNED NOT NULL DEFAULT 0,
		user_id BIGINT NOT NULL DEFAULT 0,
		PRIMARY KEY (rule_id, month),
		INDEX user_month (user_id, month)
	)`,
	`CREATE TABLE IF NOT EXISTS bw_history (
		server_id VARCHAR(64) NOT NULL,
		ts DATETIME NOT NULL,
		rx_bps BIGINT NOT NULL,
		tx_bps BIGINT NOT NULL,
		PRIMARY KEY (server_id, ts),
		INDEX (ts)
	)`,
	`CREATE TABLE IF NOT EXISTS settings (k VARCHAR(64) PRIMARY KEY, v TEXT NOT NULL)`,
	// Metered traffic, one row per purchase: valid for trafficValidDays
	// from then; use takes from the row that expires first.
	`CREATE TABLE IF NOT EXISTS traffic_lots (
		id BIGINT AUTO_INCREMENT PRIMARY KEY,
		user_id BIGINT NOT NULL,
		bytes BIGINT UNSIGNED NOT NULL,
		left_bytes BIGINT UNSIGNED NOT NULL,
		expires_at DATETIME NOT NULL,
		created_at DATETIME NOT NULL,
		INDEX user_expires (user_id, expires_at)
	)`,
	// Traffic per rule per hour (UTC, by when the panel received it), for the
	// last-24-hours numbers; kept two days.
	`CREATE TABLE IF NOT EXISTS traffic_hourly (
		rule_id BIGINT NOT NULL,
		hour DATETIME NOT NULL,
		user_id BIGINT NOT NULL DEFAULT 0,
		in_bytes BIGINT UNSIGNED NOT NULL DEFAULT 0,
		out_bytes BIGINT UNSIGNED NOT NULL DEFAULT 0,
		PRIMARY KEY (rule_id, hour),
		INDEX user_hour (user_id, hour),
		INDEX (hour)
	)`,
	// A rule's traffic statistics cleared by its owner: the month's counts at
	// that moment, taken off what the rules page shows. Only the display: the
	// traffic table (quota, billing) is not touched.
	`CREATE TABLE IF NOT EXISTS rule_stats (
		rule_id BIGINT PRIMARY KEY,
		user_id BIGINT NOT NULL,
		month CHAR(7) NOT NULL,
		in_bytes BIGINT UNSIGNED NOT NULL DEFAULT 0,
		out_bytes BIGINT UNSIGNED NOT NULL DEFAULT 0,
		cleared_at DATETIME NOT NULL,
		INDEX (user_id)
	)`,
	// Named leases: which panel process holds a job only one process may run
	// at a time (the Telegram poller, row "tgbot", see tgLease). holder: that
	// process's machine id.
	`CREATE TABLE IF NOT EXISTS leases (
		name VARCHAR(32) PRIMARY KEY,
		holder VARCHAR(64) NOT NULL,
		since DATETIME NOT NULL
	)`,
	// Servers off the entry names for load (shed.go), until when.
	`CREATE TABLE IF NOT EXISTS shed_off (
		server_id VARCHAR(64) PRIMARY KEY,
		until DATETIME NOT NULL
	)`,
	// Servers an admin removed: their agents are refused (410) until an
	// admin allows them again (remove.go).
	`CREATE TABLE IF NOT EXISTS removed_servers (
		server_id VARCHAR(64) PRIMARY KEY,
		name VARCHAR(64) NOT NULL,
		ipv4 VARCHAR(15) NOT NULL DEFAULT '',
		ipv6 VARCHAR(45) NOT NULL DEFAULT '',
		at DATETIME NOT NULL,
		deadline DATETIME NOT NULL
	)`,
	// Telegram binding and login requests (tgbot.go). code_hash: the code in
	// the t.me link; browser_hash: the secret only the page that asked holds.
	`CREATE TABLE IF NOT EXISTS tg_auth (
		code_hash CHAR(64) PRIMARY KEY,
		kind VARCHAR(8) NOT NULL,
		user_id BIGINT NOT NULL DEFAULT 0,
		browser_hash CHAR(64) NOT NULL,
		status VARCHAR(8) NOT NULL DEFAULT 'new',
		tg_id BIGINT NOT NULL DEFAULT 0,
		ip VARCHAR(64) NOT NULL DEFAULT '',
		ua VARCHAR(200) NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		expires_at DATETIME NOT NULL,
		INDEX (expires_at)
	)`,
	`CREATE TABLE IF NOT EXISTS tg_deletes (
		chat_id BIGINT NOT NULL,
		message_id BIGINT NOT NULL,
		due DATETIME NOT NULL,
		PRIMARY KEY (chat_id, message_id),
		INDEX (due)
	)`,
	// USDT: where each chain's watcher has read to, and every transfer to
	// the wallet it saw (order_id once it paid an order).
	`CREATE TABLE IF NOT EXISTS usdt_scan (
		chain VARCHAR(8) PRIMARY KEY,
		addr CHAR(42) NOT NULL,
		next_block BIGINT UNSIGNED NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS usdt_payments (
		chain VARCHAR(8) NOT NULL,
		tx_hash CHAR(66) NOT NULL,
		log_index INT NOT NULL,
		block BIGINT UNSIGNED NOT NULL,
		block_time DATETIME NOT NULL,
		from_addr CHAR(42) NOT NULL,
		micro BIGINT NOT NULL,
		order_id VARCHAR(32) NULL,
		how VARCHAR(8) NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		PRIMARY KEY (chain, tx_hash, log_index),
		INDEX (order_id),
		INDEX (block_time)
	)`,
}

// seedPlans go into an empty plans table: the free plan, and the metered plan
// off sale with no ports (the admin page creates monthly plans, not the
// metered one). An administrator sets the per-TB price in 管理 → 设置 → 流量价格,
// then the metered plan's ports, and puts it on sale in 管理 → 套餐.
var seedPlans = []Plan{
	{Name: "免费", Ports: 0, PriceFen: 0, Sort: 0, Active: true},
	{Name: "按流量", Ports: 0, Sort: 50, Metered: true},
}

func isMySQLErr(err error, code uint16) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == code
}

// migrate creates the tables that do not exist yet and fills an empty plans
// table with seedPlans.
func migrate(ctx context.Context, db *sql.DB) error {
	for _, s := range schema {
		if _, err := db.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM plans`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		for _, p := range seedPlans {
			if _, err := db.ExecContext(ctx, `INSERT INTO plans (name, ports, price_fen, sort, active, traffic_gb, metered) VALUES (?,?,?,?,?,?,?)`, p.Name, p.Ports, p.PriceFen, p.Sort, p.Active, p.TrafficGB, p.Metered); err != nil {
				return err
			}
		}
	}
	return nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// bumpVersion marks cached data as changed: the panel reloads its cache when
// the version moves. Must run in the same transaction as the write it
// announces.
func bumpVersion(ctx context.Context, tx execer) (int64, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE meta SET v = v + 1 WHERE k = 'version'`); err != nil {
		return 0, err
	}
	var v int64
	err := tx.QueryRowContext(ctx, `SELECT v FROM meta WHERE k = 'version'`).Scan(&v)
	return v, err
}

// writeTx runs fn in a transaction, bumps the version, commits, then
// refreshes the panel's cache so the change applies at once.
func (a *App) writeTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return errDB
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if _, err := bumpVersion(ctx, tx); err != nil {
		return errDB
	}
	if err := tx.Commit(); err != nil {
		return errDB
	}
	a.store.reloadNow()
	return nil
}

// CheckDB connects to the database (db.plain, or through realm-dbgate),
// creates the tables if needed and prints the cache version:
// realm-panel -check-db (install-panel.sh runs it).
func CheckDB(ctx context.Context, c *Config) error {
	db, err := openDB(c)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		return err
	}
	var v int64
	if err := db.QueryRowContext(ctx, `SELECT v FROM meta WHERE k='version'`).Scan(&v); err != nil {
		return err
	}
	fmt.Printf("database ok: tables ready, version %d\n", v)
	return nil
}
