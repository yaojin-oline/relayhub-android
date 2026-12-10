package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"relayhub/internal/model"
)

type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS sites (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL DEFAULT '',
    remark TEXT NOT NULL DEFAULT '',
    avatar TEXT NOT NULL DEFAULT '',
    base_url TEXT NOT NULL,
    domain TEXT NOT NULL DEFAULT '',
    adapter TEXT NOT NULL DEFAULT 'auto',
    account TEXT NOT NULL,
    password_enc TEXT NOT NULL DEFAULT '',
    currency_rate REAL NOT NULL DEFAULT 1.0,
    quota_per_unit REAL NOT NULL DEFAULT 500000,
    session_enc TEXT NOT NULL DEFAULT '',
    access_token TEXT NOT NULL DEFAULT '',
    token_type TEXT NOT NULL DEFAULT 'Bearer',
    use_proxy INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active',
    last_error TEXT NOT NULL DEFAULT '',
    checkin_enabled INTEGER NOT NULL DEFAULT 0,
    checked_in_today INTEGER NOT NULL DEFAULT 0,
    last_checkin_date TEXT NOT NULL DEFAULT '',
    last_login_at TEXT,
    last_sync_at TEXT,
    last_log_ts INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    meta_json TEXT NOT NULL DEFAULT '{}',
    UNIQUE(base_url, account)
);
CREATE TABLE IF NOT EXISTS snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    ts TEXT NOT NULL,
    balance REAL NOT NULL DEFAULT 0,
    balance_cny REAL NOT NULL DEFAULT 0,
    quota REAL NOT NULL DEFAULT 0,
    used_quota REAL NOT NULL DEFAULT 0,
    today_used REAL NOT NULL DEFAULT 0,
    today_used_cny REAL NOT NULL DEFAULT 0,
    week_used REAL NOT NULL DEFAULT 0,
    week_used_cny REAL NOT NULL DEFAULT 0,
    total_used REAL NOT NULL DEFAULT 0,
    total_used_cny REAL NOT NULL DEFAULT 0,
    request_count INTEGER NOT NULL DEFAULT 0,
    checkin_enabled INTEGER NOT NULL DEFAULT 0,
    checked_in_today INTEGER NOT NULL DEFAULT 0,
    raw_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_snapshots_site_ts ON snapshots(site_id, ts);
CREATE INDEX IF NOT EXISTS idx_snapshots_site_id ON snapshots(site_id, id);
CREATE TABLE IF NOT EXISTS usage_records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    ext_id TEXT NOT NULL,
    ts INTEGER NOT NULL,
    day TEXT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    quota REAL NOT NULL DEFAULT 0,
    cost REAL NOT NULL DEFAULT 0,
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    token_name TEXT NOT NULL DEFAULT '',
    request_id TEXT NOT NULL DEFAULT '',
    raw_json TEXT NOT NULL DEFAULT '{}',
    UNIQUE(site_id, ext_id)
);
CREATE INDEX IF NOT EXISTS idx_usage_site_ts ON usage_records(site_id, ts);
CREATE INDEX IF NOT EXISTS idx_usage_site_day ON usage_records(site_id, day);
CREATE INDEX IF NOT EXISTS idx_usage_ts ON usage_records(ts);
CREATE INDEX IF NOT EXISTS idx_usage_site_req ON usage_records(site_id, request_id);
CREATE INDEX IF NOT EXISTS idx_usage_day ON usage_records(day);
CREATE INDEX IF NOT EXISTS idx_usage_model ON usage_records(model);
CREATE TABLE IF NOT EXISTS log_cursors (
    site_id INTEGER PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
    watermark_ts INTEGER NOT NULL DEFAULT 0,
    head_ts INTEGER NOT NULL DEFAULT 0,
    backfill_done INTEGER NOT NULL DEFAULT 0,
    pending_slices_json TEXT NOT NULL DEFAULT '[]',
    cooldown_until INTEGER NOT NULL DEFAULT 0,
    consecutive_429 INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS daily_stats (
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    day TEXT NOT NULL,
    cost REAL NOT NULL DEFAULT 0,
    cost_std REAL NOT NULL DEFAULT 0,
    requests INTEGER NOT NULL DEFAULT 0,
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    source TEXT NOT NULL DEFAULT 'logs',
    PRIMARY KEY (site_id, day)
);
CREATE INDEX IF NOT EXISTS idx_daily_day ON daily_stats(day);
CREATE TABLE IF NOT EXISTS models (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    model_name TEXT NOT NULL,
    base_name TEXT NOT NULL DEFAULT '',
    tag TEXT NOT NULL DEFAULT '',
    quota_type INTEGER NOT NULL DEFAULT 0,
    input_price REAL NOT NULL DEFAULT 0,
    output_price REAL NOT NULL DEFAULT 0,
    per_call_price REAL NOT NULL DEFAULT 0,
    ratio REAL NOT NULL DEFAULT 0,
    completion_ratio REAL NOT NULL DEFAULT 1,
    group_ratio REAL NOT NULL DEFAULT 1,
    raw_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    UNIQUE(site_id, model_name)
);
CREATE INDEX IF NOT EXISTS idx_models_base ON models(base_name);
CREATE TABLE IF NOT EXISTS sync_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER,
    kind TEXT NOT NULL,
    status TEXT NOT NULL,
    message TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    finished_at TEXT,
    detail_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_sync_runs_started ON sync_runs(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_sync_runs_site ON sync_runs(site_id);
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS profile_days (
    day TEXT PRIMARY KEY,
    cost REAL NOT NULL DEFAULT 0,
    expected REAL NOT NULL DEFAULT 0,
    ratio REAL NOT NULL DEFAULT 0,
    weekday INTEGER NOT NULL DEFAULT 1,
    accepted INTEGER NOT NULL DEFAULT 0,
    evaluated_at TEXT NOT NULL
);
`

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// OmitHost also keeps Windows drive letters in the path (file:C:/...),
	// rather than interpreting the drive as a URI authority.
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(absPath), OmitHost: true}
	// All explicit transactions in this store write. Acquiring the write lock
	// at BEGIN avoids deferred read-to-write upgrades failing with SQLITE_BUSY;
	// WAL readers can continue while another writer waits for busy_timeout.
	dsn := uri.String() +
		"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			_ = db.Close()
		}
	}()
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(time.Hour)
	if err := db.Ping(); err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema + notificationSchema); err != nil {
		return nil, err
	}
	// Lightweight in-place migrations for databases created by older builds.
	if err := ensureColumn(db, "sites", "use_proxy", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return nil, err
	}
	for _, col := range []struct{ name, decl string }{{"verify_code", "TEXT NOT NULL DEFAULT ''"}, {"group_id", "TEXT NOT NULL DEFAULT ''"}} {
		if err := ensureColumn(db, "user_notify_binding", col.name, col.decl); err != nil {
			return nil, err
		}
	}
	ready = true
	return &Store{db: db}, nil
}

// ensureColumn adds a column to an existing table when it is missing. SQLite
// has no "ADD COLUMN IF NOT EXISTS", so the schema is inspected first.
func ensureColumn(db *sql.DB, table, column, decl string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if strings.EqualFold(name, column) {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + decl)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

func NowISO() string {
	return time.Now().Format(time.RFC3339)
}

func (s *Store) GetSettings() (model.Settings, error) {
	settings := model.DefaultSettings()
	var raw string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key='app_settings'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, s.SaveSettings(settings)
	}
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return settings, err
	}
	if settings.SyncConcurrency <= 0 {
		settings.SyncConcurrency = 4
	}
	if settings.RequestTimeout <= 0 {
		settings.RequestTimeout = 30
	}
	if settings.LogBackfillDays <= 0 {
		settings.LogBackfillDays = 30
	} else if settings.LogBackfillDays > 365 {
		settings.LogBackfillDays = 365
	}
	if settings.LogPageSize <= 0 {
		settings.LogPageSize = 100
	} else if settings.LogPageSize > 1000 {
		settings.LogPageSize = 1000
	}
	if settings.MaxPagesPerSync <= 0 {
		settings.MaxPagesPerSync = 5
	} else if settings.MaxPagesPerSync > 100 {
		settings.MaxPagesPerSync = 100
	}
	if settings.ProfileThreshold <= 0 {
		settings.ProfileThreshold = 1.5
	}
	if settings.ProfileMinSamples <= 0 {
		settings.ProfileMinSamples = 3
	}
	if settings.CaptchaTimeout <= 0 {
		settings.CaptchaTimeout = 120
	}
	if settings.SyncIntervalMinutes <= 0 {
		settings.SyncIntervalMinutes = 5
	}
	settings.ModelSquareIntervalMinutes = settings.ModelSquareInterval()
	settings.NormalizeNotifications()
	return settings, nil
}

func (s *Store) SaveSettings(settings model.Settings) error {
	settings.NormalizeNotifications()
	settings.SMTPPassword = ""
	settings.QQBotSecret = ""
	b, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		`INSERT INTO settings(key,value) VALUES('app_settings',?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(b))
	return err
}

func (s *Store) GetKV(key string) (string, bool) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&value)
	if err != nil {
		return "", false
	}
	return value, true
}

func (s *Store) SetKV(key, value string) error {
	_, err := s.db.Exec(
		`INSERT INTO settings(key,value) VALUES(?,?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) CreateSite(site *model.Site) (int64, error) {
	now := NowISO()
	if site.CreatedAt == "" {
		site.CreatedAt = now
	}
	site.UpdatedAt = now
	res, err := s.db.Exec(`INSERT INTO sites(
		name,remark,avatar,base_url,domain,adapter,account,password_enc,currency_rate,
		quota_per_unit,session_enc,access_token,token_type,use_proxy,status,last_error,checkin_enabled,
		checked_in_today,last_checkin_date,created_at,updated_at,meta_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		site.Name, site.Remark, site.Avatar, site.BaseURL, site.Domain, site.Adapter,
		site.Account, site.PasswordEnc, site.CurrencyRate, site.QuotaPerUnit,
		site.SessionEnc, site.AccessToken, site.TokenType, boolInt(site.UseProxy), site.Status, site.LastError,
		boolInt(site.CheckinEnabled), boolInt(site.CheckedInToday), site.LastCheckinDay,
		site.CreatedAt, site.UpdatedAt, site.MetaJSON)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	site.ID = id
	return id, nil
}

func (s *Store) UpdateSite(site *model.Site) error {
	site.UpdatedAt = NowISO()
	_, err := s.db.Exec(`UPDATE sites SET name=?,remark=?,avatar=?,base_url=?,domain=?,
		adapter=?,account=?,password_enc=?,currency_rate=?,quota_per_unit=?,use_proxy=?,status=?,
		last_error=?,session_enc=?,access_token=?,token_type=?,last_log_ts=?,
		updated_at=?,meta_json=? WHERE id=?`,
		site.Name, site.Remark, site.Avatar, site.BaseURL, site.Domain, site.Adapter,
		site.Account, site.PasswordEnc, site.CurrencyRate, site.QuotaPerUnit, boolInt(site.UseProxy),
		site.Status, site.LastError, site.SessionEnc, site.AccessToken, site.TokenType,
		site.LastLogTS, site.UpdatedAt, site.MetaJSON, site.ID)
	return err
}

// UpdateSitePublicMeta stores branding (name / avatar / quota unit) discovered
// without any credentials, so a site that was never logged in still shows its
// real name and icon instead of being dropped.
func (s *Store) UpdateSitePublicMeta(id int64, name, avatar string, quotaPerUnit float64) error {
	_, err := s.db.Exec(`UPDATE sites SET
		name=CASE WHEN ?<>'' THEN ? ELSE name END,
		avatar=CASE WHEN ?<>'' THEN ? ELSE avatar END,
		quota_per_unit=CASE WHEN ?>0 THEN ? ELSE quota_per_unit END,
		updated_at=? WHERE id=?`,
		name, name, avatar, avatar, quotaPerUnit, quotaPerUnit, NowISO(), id)
	return err
}

func (s *Store) UpdateSiteAdapter(id int64, adapter string) error {
	_, err := s.db.Exec(`UPDATE sites SET adapter=?, updated_at=? WHERE id=?`, adapter, NowISO(), id)
	return err
}

func (s *Store) UpdateSitePassword(id int64, passwordEnc string) error {
	_, err := s.db.Exec(`UPDATE sites SET password_enc=?, updated_at=? WHERE id=?`,
		passwordEnc, NowISO(), id)
	return err
}

func (s *Store) SaveSession(id int64, sessionEnc, tokenType string) error {
	// Access tokens live inside the encrypted session blob. Keep the legacy
	// access_token column empty instead of storing a plaintext copy.
	_, err := s.db.Exec(`UPDATE sites SET session_enc=?, access_token='', token_type=?, updated_at=? WHERE id=?`,
		sessionEnc, tokenType, NowISO(), id)
	return err
}

func (s *Store) UpdateSiteAfterLogin(id int64, adapter, name, avatar string, quotaPerUnit float64) error {
	_, err := s.db.Exec(`UPDATE sites SET adapter=?, name=CASE WHEN ?<>'' THEN ? ELSE name END,
		avatar=CASE WHEN ?<>'' THEN ? ELSE avatar END,
		quota_per_unit=CASE WHEN ?>0 THEN ? ELSE quota_per_unit END,
		last_login_at=?, status='active', last_error='', updated_at=? WHERE id=?`,
		adapter, name, name, avatar, avatar, quotaPerUnit, quotaPerUnit,
		NowISO(), NowISO(), id)
	return err
}

func (s *Store) UpdateSiteSyncState(id int64, status, lastError string, checkinEnabled, checkedIn bool, lastCheckinDay string) error {
	_, err := s.db.Exec(`UPDATE sites SET status=?, last_error=?, checkin_enabled=?,
		checked_in_today=?, last_checkin_date=?, last_sync_at=?, updated_at=? WHERE id=?`,
		status, lastError, boolInt(checkinEnabled), boolInt(checkedIn), lastCheckinDay,
		NowISO(), NowISO(), id)
	return err
}

// UpdateSiteLastError leaves account status, log sync watermarks and checkin state intact.
func (s *Store) UpdateSiteLastError(id int64, lastError string) error {
	_, err := s.db.Exec(`UPDATE sites SET last_error=?, updated_at=? WHERE id=?`, lastError, NowISO(), id)
	return err
}

func (s *Store) UpdateLastLogTS(id int64, ts int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE sites SET last_log_ts=? WHERE id=?`, ts, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO log_cursors(site_id,watermark_ts,head_ts,backfill_done,pending_slices_json,updated_at)
		VALUES(?,?,?,1,'[]',?)
		ON CONFLICT(site_id) DO UPDATE SET watermark_ts=excluded.watermark_ts, updated_at=excluded.updated_at`,
		id, ts, ts, NowISO()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetLogCursor(siteID int64) (*model.LogCursor, error) {
	c := &model.LogCursor{SiteID: siteID}
	var backfillDone int
	var slicesJSON string
	err := s.db.QueryRow(`SELECT watermark_ts,head_ts,backfill_done,pending_slices_json,cooldown_until,consecutive_429,last_error,updated_at
		FROM log_cursors WHERE site_id=?`, siteID).Scan(
		&c.WatermarkTS, &c.HeadTS, &backfillDone, &slicesJSON,
		&c.CooldownUntil, &c.Consecutive429, &c.LastError, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		var legacyTS int64
		err := s.db.QueryRow(`SELECT last_log_ts FROM sites WHERE id=?`, siteID).Scan(&legacyTS)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("读取站点 %d 的日志水位线: %w", siteID, err)
		}
		if legacyTS > 0 {
			c.WatermarkTS = legacyTS
			c.HeadTS = legacyTS
			c.BackfillDone = true
		}
		return c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取站点 %d 的日志游标: %w", siteID, err)
	}
	c.BackfillDone = backfillDone != 0
	if strings.TrimSpace(slicesJSON) != "" {
		if err := json.Unmarshal([]byte(slicesJSON), &c.PendingSlices); err != nil {
			return nil, fmt.Errorf("解析站点 %d 的日志游标: %w", siteID, err)
		}
	}
	return c, nil
}

func (s *Store) SaveLogCursor(c *model.LogCursor) error {
	if c == nil {
		return nil
	}
	slices := c.PendingSlices
	if slices == nil {
		slices = []model.LogSlice{}
	}
	b, err := json.Marshal(slices)
	if err != nil {
		return err
	}
	c.UpdatedAt = NowISO()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO log_cursors(site_id,watermark_ts,head_ts,backfill_done,pending_slices_json,cooldown_until,consecutive_429,last_error,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(site_id) DO UPDATE SET
			watermark_ts=excluded.watermark_ts,
			head_ts=excluded.head_ts,
			backfill_done=excluded.backfill_done,
			pending_slices_json=excluded.pending_slices_json,
			cooldown_until=excluded.cooldown_until,
			consecutive_429=excluded.consecutive_429,
			last_error=excluded.last_error,
			updated_at=excluded.updated_at`,
		c.SiteID, c.WatermarkTS, c.HeadTS, boolInt(c.BackfillDone), string(b),
		c.CooldownUntil, c.Consecutive429, truncate(c.LastError, 500), c.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sites SET last_log_ts=? WHERE id=?`, c.WatermarkTS, c.SiteID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ResetLogCursor(siteID int64) error {
	return s.SaveLogCursor(&model.LogCursor{SiteID: siteID})
}

func (s *Store) GetSite(id int64) (*model.Site, error) {
	row := s.db.QueryRow(siteSelect+` WHERE id=?`, id)
	return scanSite(row)
}

func (s *Store) ListSites() ([]model.Site, error) {
	rows, err := s.db.Query(siteSelect + ` ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Site
	for rows.Next() {
		site, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *site)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSite(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM sync_runs WHERE site_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sites WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

const siteSelect = `SELECT id,name,remark,avatar,base_url,domain,adapter,account,
	password_enc,currency_rate,quota_per_unit,session_enc,access_token,token_type,
	use_proxy,status,last_error,checkin_enabled,checked_in_today,last_checkin_date,
	COALESCE(last_login_at,''),COALESCE(last_sync_at,''),last_log_ts,created_at,updated_at,meta_json
	FROM sites`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSite(row rowScanner) (*model.Site, error) {
	var site model.Site
	var checkinEnabled, checkedIn, useProxy int
	err := row.Scan(&site.ID, &site.Name, &site.Remark, &site.Avatar, &site.BaseURL,
		&site.Domain, &site.Adapter, &site.Account, &site.PasswordEnc, &site.CurrencyRate,
		&site.QuotaPerUnit, &site.SessionEnc, &site.AccessToken, &site.TokenType,
		&useProxy, &site.Status, &site.LastError, &checkinEnabled, &checkedIn, &site.LastCheckinDay,
		&site.LastLoginAt, &site.LastSyncAt, &site.LastLogTS, &site.CreatedAt,
		&site.UpdatedAt, &site.MetaJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	site.CheckinEnabled = checkinEnabled != 0
	site.CheckedInToday = checkedIn != 0
	site.UseProxy = useProxy != 0
	return &site, nil
}

func (s *Store) InsertSnapshot(snap *model.Snapshot) error {
	res, err := s.db.Exec(`INSERT INTO snapshots(site_id,ts,balance,balance_cny,quota,used_quota,
		today_used,today_used_cny,week_used,week_used_cny,total_used,total_used_cny,
		request_count,checkin_enabled,checked_in_today,raw_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		snap.SiteID, snap.TS, snap.Balance, snap.BalanceCNY, snap.Quota, snap.UsedQuota,
		snap.TodayUsed, snap.TodayUsedCNY, snap.WeekUsed, snap.WeekUsedCNY,
		snap.TotalUsed, snap.TotalUsedCNY, snap.RequestCount,
		boolInt(snap.CheckinEnabled), boolInt(snap.CheckedInToday), snap.RawJSON)
	if err != nil {
		return err
	}
	snap.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) LatestSnapshots() (map[int64]model.Snapshot, error) {
	return s.latestSnapshots(false, 0)
}

// LatestSnapshot only reads the requested site's newest snapshot.
func (s *Store) LatestSnapshot(siteID int64) (*model.Snapshot, error) {
	snaps, err := s.latestSnapshots(true, siteID)
	if err != nil {
		return nil, err
	}
	if snap, ok := snaps[siteID]; ok {
		return &snap, nil
	}
	return nil, nil
}

func (s *Store) latestSnapshots(single bool, siteID int64) (map[int64]model.Snapshot, error) {
	query := `SELECT s.* FROM snapshots s
		JOIN sites t ON s.id=(SELECT id FROM snapshots WHERE site_id=t.id ORDER BY id DESC LIMIT 1)`
	var args []any
	if single {
		query = `SELECT * FROM snapshots WHERE site_id=? ORDER BY id DESC LIMIT 1`
		args = append(args, siteID)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]model.Snapshot{}
	for rows.Next() {
		var snap model.Snapshot
		var checkinEnabled, checkedIn int
		if err := rows.Scan(&snap.ID, &snap.SiteID, &snap.TS, &snap.Balance, &snap.BalanceCNY,
			&snap.Quota, &snap.UsedQuota, &snap.TodayUsed, &snap.TodayUsedCNY,
			&snap.WeekUsed, &snap.WeekUsedCNY, &snap.TotalUsed, &snap.TotalUsedCNY,
			&snap.RequestCount, &checkinEnabled, &checkedIn, &snap.RawJSON); err != nil {
			return nil, err
		}
		snap.CheckinEnabled = checkinEnabled != 0
		snap.CheckedInToday = checkedIn != 0
		out[snap.SiteID] = snap
	}
	return out, rows.Err()
}

func (s *Store) PruneSnapshots(beforeISO string) error {
	_, err := s.db.Exec(`DELETE FROM snapshots WHERE ts < ?`, beforeISO)
	return err
}

func (s *Store) PruneSyncRuns(beforeISO string) error {
	_, err := s.db.Exec(`DELETE FROM sync_runs WHERE started_at < ?`, beforeISO)
	return err
}

func (s *Store) InsertUsage(siteID int64, records []model.UsageRecord) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	reqDupStmt, err := tx.Prepare(`SELECT EXISTS(
		SELECT 1 FROM usage_records
		WHERE site_id=? AND request_id=? AND ts=? AND model=? AND quota=? AND prompt_tokens=? AND completion_tokens=?
		LIMIT 1
	)`)
	if err != nil {
		return 0, err
	}
	defer reqDupStmt.Close()
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO usage_records(
		site_id,ext_id,ts,day,model,quota,cost,prompt_tokens,completion_tokens,
		token_name,request_id,raw_json) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	type fpKey struct {
		reqID, model             string
		ts, promptToks, compToks int64
		quota                    float64
	}
	seenExt := make(map[string]struct{}, len(records))
	seenFP := make(map[fpKey]struct{}, len(records))
	inserted := 0
	affectedDays := map[string]bool{}
	for _, r := range records {
		if _, dup := seenExt[r.ExtID]; dup {
			continue
		}
		seenExt[r.ExtID] = struct{}{}
		if r.RequestID != "" {
			k := fpKey{r.RequestID, r.Model, r.TS, r.PromptTokens, r.CompletionTokens, r.Quota}
			if _, dup := seenFP[k]; dup {
				continue
			}
			seenFP[k] = struct{}{}
			var exists int
			if err := reqDupStmt.QueryRow(siteID, r.RequestID, r.TS, r.Model, r.Quota, r.PromptTokens, r.CompletionTokens).Scan(&exists); err != nil {
				return 0, err
			}
			if exists != 0 {
				continue
			}
		}
		res, err := stmt.Exec(siteID, r.ExtID, r.TS, r.Day, r.Model, r.Quota, r.Cost,
			r.PromptTokens, r.CompletionTokens, r.TokenName, r.RequestID, r.RawJSON)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted++
			affectedDays[r.Day] = true
		}
	}
	for day := range affectedDays {
		if _, err := tx.Exec(`DELETE FROM daily_stats WHERE site_id=? AND day=?`, siteID, day); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO daily_stats(site_id,day,cost,cost_std,requests,
			prompt_tokens,completion_tokens,source)
			SELECT site_id,day,COALESCE(SUM(cost),0),COALESCE(SUM(cost),0),COUNT(*),
			COALESCE(SUM(prompt_tokens),0),COALESCE(SUM(completion_tokens),0),'logs'
			FROM usage_records WHERE site_id=? AND day=? GROUP BY site_id,day`, siteID, day); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

func (s *Store) ReplaceModels(siteID int64, models []model.ModelPrice) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM models WHERE site_id=?`, siteID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO models(site_id,model_name,base_name,tag,quota_type,
		input_price,output_price,per_call_price,ratio,completion_ratio,group_ratio,raw_json,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := NowISO()
	for _, m := range models {
		if m.ModelName == "" {
			continue
		}
		if _, err := stmt.Exec(siteID, m.ModelName, m.BaseName, m.Tag, m.QuotaType,
			m.InputPrice, m.OutputPrice, m.PerCallPrice, m.Ratio, m.CompletionRatio,
			m.GroupRatio, m.RawJSON, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) CountModels() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM models`).Scan(&n)
	return n, err
}

func (s *Store) HasSiteModels(siteID int64) (bool, error) {
	var exists int
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM models WHERE site_id=?)`, siteID).Scan(&exists)
	return exists != 0, err
}

type ModelRow struct {
	model.ModelPrice
	SiteName     string  `json:"site_name"`
	SiteAvatar   string  `json:"site_avatar"`
	SiteDomain   string  `json:"site_domain"`
	CurrencyRate float64 `json:"currency_rate"`
}

func (s *Store) ListModels() ([]ModelRow, error) {
	rows, err := s.db.Query(`SELECT m.site_id,m.model_name,m.base_name,m.tag,m.quota_type,
		m.input_price,m.output_price,m.per_call_price,m.ratio,m.completion_ratio,
		m.group_ratio,m.raw_json,m.updated_at,s.name,s.avatar,s.domain,s.currency_rate
		FROM models m JOIN sites s ON s.id=m.site_id
		WHERE s.status <> 'disabled' ORDER BY m.model_name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelRow
	for rows.Next() {
		var r ModelRow
		if err := rows.Scan(&r.SiteID, &r.ModelName, &r.BaseName, &r.Tag, &r.QuotaType,
			&r.InputPrice, &r.OutputPrice, &r.PerCallPrice, &r.Ratio, &r.CompletionRatio,
			&r.GroupRatio, &r.RawJSON, &r.UpdatedAt, &r.SiteName, &r.SiteAvatar,
			&r.SiteDomain, &r.CurrencyRate); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DailyTotals(fromDay, toDay string) ([]model.DailyTotal, error) {
	rows, err := s.db.Query(`SELECT day,COALESCE(SUM(cost),0),COALESCE(SUM(requests),0),
		COALESCE(SUM(prompt_tokens),0),COALESCE(SUM(completion_tokens),0)
		FROM daily_stats WHERE day>=? AND day<=? GROUP BY day ORDER BY day`, fromDay, toDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.DailyTotal
	for rows.Next() {
		var d model.DailyTotal
		if err := rows.Scan(&d.Day, &d.Cost, &d.Requests, &d.PromptTokens, &d.CompletionTokens); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) DailyBySite(fromDay, toDay string) ([]model.SiteDaily, error) {
	rows, err := s.db.Query(`SELECT site_id,day,COALESCE(SUM(cost),0),COALESCE(SUM(requests),0),
		COALESCE(SUM(prompt_tokens),0),COALESCE(SUM(completion_tokens),0)
		FROM daily_stats WHERE day>=? AND day<=? GROUP BY site_id,day ORDER BY day`, fromDay, toDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SiteDaily
	for rows.Next() {
		var d model.SiteDaily
		if err := rows.Scan(&d.SiteID, &d.Day, &d.Cost, &d.Requests, &d.PromptTokens, &d.CompletionTokens); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) AllDailyTotals() ([]model.DailyTotal, error) {
	return s.DailyTotals("0000-01-01", "9999-12-31")
}

func (s *Store) SumCost(fromDay, toDay string) (float64, error) {
	var v float64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(cost),0) FROM daily_stats WHERE day>=? AND day<=?`,
		fromDay, toDay).Scan(&v)
	return v, err
}

func (s *Store) TopModels(fromDay, toDay string, limit int) ([]model.ModelUsage, error) {
	rows, err := s.db.Query(`SELECT model,COALESCE(SUM(cost),0) AS c,COUNT(*),
		COALESCE(SUM(prompt_tokens+completion_tokens),0)
		FROM usage_records WHERE day>=? AND day<=? AND model<>''
		GROUP BY model ORDER BY c DESC LIMIT ?`, fromDay, toDay, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ModelUsage
	for rows.Next() {
		var m model.ModelUsage
		if err := rows.Scan(&m.Model, &m.Cost, &m.Requests, &m.Tokens); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) TopSites(fromDay, toDay string, limit int) ([]model.SiteUsage, error) {
	rows, err := s.db.Query(`SELECT site_id,COALESCE(SUM(cost),0) AS c,COALESCE(SUM(requests),0)
		FROM daily_stats WHERE day>=? AND day<=? GROUP BY site_id ORDER BY c DESC LIMIT ?`,
		fromDay, toDay, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SiteUsage
	for rows.Next() {
		var u model.SiteUsage
		if err := rows.Scan(&u.SiteID, &u.Cost, &u.Requests); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) FirstUsageDay() (string, error) {
	var day string
	err := s.db.QueryRow(`SELECT COALESCE(MIN(day),'') FROM daily_stats`).Scan(&day)
	return day, err
}

func (s *Store) Logs(filter model.LogFilter) ([]model.LogEntry, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if filter.SiteID > 0 {
		where = append(where, "u.site_id=?")
		args = append(args, filter.SiteID)
	}
	if filter.Model != "" {
		where = append(where, "u.model LIKE ?")
		args = append(args, "%"+filter.Model+"%")
	}
	if filter.From != "" {
		where = append(where, "u.day>=?")
		args = append(args, filter.From)
	}
	if filter.To != "" {
		where = append(where, "u.day<=?")
		args = append(args, filter.To)
	}
	whereSQL := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM usage_records u WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.Size < 1 || filter.Size > 200 {
		filter.Size = 50
	}
	// Clamp to an empty page before calculating an offset that could overflow.
	if total == 0 || filter.Page > (total-1)/filter.Size+1 {
		return nil, total, nil
	}
	query := `SELECT u.id,u.site_id,s.name,s.avatar,u.ts,u.day,u.model,u.cost,
		u.prompt_tokens,u.completion_tokens,u.token_name,u.request_id
		FROM usage_records u JOIN sites s ON s.id=u.site_id
		WHERE ` + whereSQL + ` ORDER BY u.ts DESC, u.id DESC LIMIT ? OFFSET ?`
	args = append(args, filter.Size, (filter.Page-1)*filter.Size)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []model.LogEntry
	for rows.Next() {
		var e model.LogEntry
		if err := rows.Scan(&e.ID, &e.SiteID, &e.SiteName, &e.SiteAvatar, &e.TS, &e.Day,
			&e.Model, &e.Cost, &e.PromptTokens, &e.CompletionTokens, &e.TokenName,
			&e.RequestID); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (s *Store) DistinctLogModels() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT model FROM usage_records WHERE model<>'' ORDER BY model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type ModelPerfRow struct {
	SiteID               int64
	SiteAdapter          string
	Model                string
	Requests30d          int64
	CompletionTokens30d  int64
	CompletionSamples30d int64
	LastUsedAt           int64
	LatencySumMs30d      int64
	LatencySamples30d    int64
	TpsOutputTokens30d   int64
	TpsGenMs30d          int64
	LatencySumMs24h      int64
	LatencySamples24h    int64
	TpsOutputTokens24h   int64
	TpsGenMs24h          int64
}

type ModelHourlyPerfRow struct {
	SiteID          int64
	SiteAdapter     string
	Model           string
	BucketTS        int64
	Requests        int64
	LatencySumMs    int64
	LatencySamples  int64
	TtftSumMs       int64
	TtftSamples     int64
	TpsOutputTokens int64
	TpsGenMs        int64
}

type usageTiming struct {
	LatencyMs int64
	TtftMs    int64
}

func jsonFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

func parseUsageTiming(adapter, rawJSON string) usageTiming {
	if rawJSON == "" || rawJSON == "{}" {
		return usageTiming{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &m); err != nil {
		return usageTiming{}
	}
	var out usageTiming
	if strings.EqualFold(strings.TrimSpace(adapter), "sub2api") {
		if d := jsonFloat(m["duration_ms"]); d > 0 {
			out.LatencyMs = int64(math.Round(d))
		}
		if ft := jsonFloat(m["first_token_ms"]); ft > 0 {
			out.TtftMs = int64(math.Round(ft))
		}
		return out
	}
	// NewAPI / OneAPI: use_time is in seconds; other.frt (when > 0) is TTFT in ms.
	if ut := jsonFloat(m["use_time"]); ut > 0 {
		out.LatencyMs = int64(math.Round(ut * 1000))
	} else if d := jsonFloat(m["duration_ms"]); d > 0 {
		out.LatencyMs = int64(math.Round(d))
	}
	if otherRaw, ok := m["other"]; ok && otherRaw != nil {
		var otherMap map[string]any
		switch v := otherRaw.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				_ = json.Unmarshal([]byte(v), &otherMap)
			}
		case map[string]any:
			otherMap = v
		}
		if frt := jsonFloat(otherMap["frt"]); frt > 0 {
			out.TtftMs = int64(math.Round(frt))
		}
	}
	return out
}

func (s *Store) ModelPerfStats(sinceTS int64) ([]ModelPerfRow, error) {
	since24h := time.Now().Add(-24 * time.Hour).Unix()
	if sinceTS > since24h {
		since24h = sinceTS
	}
	rows, err := s.db.Query(`SELECT u.site_id, s.adapter, u.model, u.ts, u.completion_tokens,
		CASE WHEN u.ts >= ? THEN u.raw_json ELSE '' END
		FROM usage_records u
		JOIN sites s ON s.id = u.site_id
		WHERE s.status <> 'disabled' AND u.model <> ''`, sinceTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rowKey struct {
		siteID int64
		model  string
	}
	agg := map[rowKey]*ModelPerfRow{}
	order := make([]rowKey, 0)
	for rows.Next() {
		var siteID, ts, compTokens int64
		var adapter, modelName, rawJSON string
		if err := rows.Scan(&siteID, &adapter, &modelName, &ts, &compTokens, &rawJSON); err != nil {
			return nil, err
		}
		k := rowKey{siteID: siteID, model: modelName}
		r := agg[k]
		if r == nil {
			r = &ModelPerfRow{SiteID: siteID, SiteAdapter: adapter, Model: modelName}
			agg[k] = r
			order = append(order, k)
		}
		if ts > r.LastUsedAt {
			r.LastUsedAt = ts
		}
		if ts < sinceTS {
			continue
		}
		r.Requests30d++
		if compTokens > 0 {
			r.CompletionTokens30d += compTokens
			r.CompletionSamples30d++
		}
		timing := parseUsageTiming(adapter, rawJSON)
		if timing.LatencyMs > 0 {
			r.LatencySumMs30d += timing.LatencyMs
			r.LatencySamples30d++
			genMs := timing.LatencyMs
			if timing.TtftMs > 0 && timing.TtftMs < timing.LatencyMs {
				genMs = timing.LatencyMs - timing.TtftMs
			}
			if compTokens > 0 && genMs > 0 {
				r.TpsOutputTokens30d += compTokens
				r.TpsGenMs30d += genMs
			}
			if ts >= since24h {
				r.LatencySumMs24h += timing.LatencyMs
				r.LatencySamples24h++
				if compTokens > 0 && genMs > 0 {
					r.TpsOutputTokens24h += compTokens
					r.TpsGenMs24h += genMs
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ModelPerfRow, 0, len(order))
	for _, k := range order {
		out = append(out, *agg[k])
	}
	return out, nil
}

func (s *Store) ModelUsageHourlyStats(sinceTS int64) ([]ModelHourlyPerfRow, error) {
	rows, err := s.db.Query(`SELECT u.site_id, s.adapter, u.model, u.ts, u.completion_tokens, u.raw_json
		FROM usage_records u
		JOIN sites s ON s.id = u.site_id
		WHERE s.status <> 'disabled' AND u.model <> '' AND u.ts >= ?`, sinceTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rowKey struct {
		siteID   int64
		model    string
		bucketTS int64
	}
	agg := map[rowKey]*ModelHourlyPerfRow{}
	order := make([]rowKey, 0)
	for rows.Next() {
		var siteID, ts, compTokens int64
		var adapter, modelName, rawJSON string
		if err := rows.Scan(&siteID, &adapter, &modelName, &ts, &compTokens, &rawJSON); err != nil {
			return nil, err
		}
		bucketTS := ts - (ts % 3600)
		k := rowKey{siteID: siteID, model: modelName, bucketTS: bucketTS}
		r := agg[k]
		if r == nil {
			r = &ModelHourlyPerfRow{
				SiteID:      siteID,
				SiteAdapter: adapter,
				Model:       modelName,
				BucketTS:    bucketTS,
			}
			agg[k] = r
			order = append(order, k)
		}
		r.Requests++
		timing := parseUsageTiming(adapter, rawJSON)
		if timing.LatencyMs > 0 {
			r.LatencySumMs += timing.LatencyMs
			r.LatencySamples++
			if timing.TtftMs > 0 {
				r.TtftSumMs += timing.TtftMs
				r.TtftSamples++
			}
			genMs := timing.LatencyMs
			if timing.TtftMs > 0 && timing.TtftMs < timing.LatencyMs {
				genMs = timing.LatencyMs - timing.TtftMs
			}
			if compTokens > 0 && genMs > 0 {
				r.TpsOutputTokens += compTokens
				r.TpsGenMs += genMs
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ModelHourlyPerfRow, 0, len(order))
	for _, k := range order {
		out = append(out, *agg[k])
	}
	return out, nil
}

func (s *Store) StartSyncRun(kind string, siteID *int64) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO sync_runs(site_id,kind,status,started_at) VALUES(?,?, 'running',?)`,
		siteID, kind, NowISO())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FinishSyncRun(id int64, status, message string) error {
	_, err := s.db.Exec(`UPDATE sync_runs SET status=?,message=?,finished_at=? WHERE id=?`,
		status, truncate(message, 2000), NowISO(), id)
	return err
}

func (s *Store) ListSyncRuns(limit int) ([]model.SyncRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id,site_id,kind,status,message,started_at,COALESCE(finished_at,'')
		FROM sync_runs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SyncRun
	for rows.Next() {
		var r model.SyncRun
		var siteID sql.NullInt64
		if err := rows.Scan(&r.ID, &siteID, &r.Kind, &r.Status, &r.Message, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		if siteID.Valid {
			v := siteID.Int64
			r.SiteID = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SiteCountByStatus() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT status,COUNT(*) FROM sites GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		out[status] = n
	}
	return out, rows.Err()
}

func (s *Store) BackupSites() ([]map[string]any, error) {
	sites, err := s.ListSites()
	if err != nil {
		return nil, err
	}
	sort.Slice(sites, func(i, j int) bool { return sites[i].ID < sites[j].ID })
	out := make([]map[string]any, 0, len(sites))
	for _, site := range sites {
		out = append(out, map[string]any{
			"id": site.ID, "name": site.Name, "remark": site.Remark, "base_url": site.BaseURL,
			"adapter": site.Adapter, "account": site.Account, "currency_rate": site.CurrencyRate,
			"status": site.Status, "last_sync_at": site.LastSyncAt,
		})
	}
	return out, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func DomainOf(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func (s *Store) DebugCounts() (map[string]int, error) {
	out := map[string]int{}
	for _, table := range []string{"sites", "snapshots", "usage_records", "models", "sync_runs"} {
		var n int
		if err := s.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s`, table)).Scan(&n); err != nil {
			return nil, err
		}
		out[table] = n
	}
	return out, nil
}
