package sqlite

import "context"

import (
	"database/sql"
	"errors"
	"fmt"
	"relayhub/internal/model"
	"relayhub/internal/store"
	"sort"
)

var NowISO = store.NowISO

func (s *Store) CreateSite(ctx context.Context, site *model.Site) (int64, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	now := NowISO()
	if site.CreatedAt == "" {
		site.CreatedAt = now
	}
	site.UpdatedAt = now
	res, err := s.executor().ExecContext(ctx, `INSERT INTO sites(
		name,remark,avatar,base_url,domain,adapter,account,password_enc,currency_rate,
		quota_per_unit,session_enc,access_token,token_type,use_proxy,status,last_error,checkin_enabled,
		checked_in_today,last_checkin_date,created_at,updated_at,meta_json)
		VALUES(?,?,?,?,?,?,?,CAST(? AS TEXT),?,?,CAST(? AS TEXT),CAST(? AS TEXT),?,?,?,?,?,?,?,?,?,?)`,
		site.Name, site.Remark, site.Avatar, site.BaseURL, site.Domain, site.Adapter,
		site.Account, nonNilBytes(site.PasswordEnc), site.CurrencyRate, site.QuotaPerUnit,
		nonNilBytes(site.SessionEnc), nonNilBytes(site.AccessToken), site.TokenType, boolInt(site.UseProxy), site.Status, site.LastError,
		boolInt(site.CheckinEnabled), boolInt(site.CheckedInToday), site.LastCheckinDay,
		site.CreatedAt, site.UpdatedAt, site.MetaJSON)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	site.ID = id
	return id, nil
}

func (s *Store) UpdateSite(ctx context.Context, site *model.Site) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	site.UpdatedAt = NowISO()
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET name=?,remark=?,avatar=?,base_url=?,domain=?,
		adapter=?,account=?,password_enc=CAST(? AS TEXT),currency_rate=?,quota_per_unit=?,use_proxy=?,status=?,
		last_error=?,session_enc=CAST(? AS TEXT),access_token=CAST(? AS TEXT),token_type=?,last_log_ts=?,
		updated_at=?,meta_json=? WHERE id=?`,
		site.Name, site.Remark, site.Avatar, site.BaseURL, site.Domain, site.Adapter,
		site.Account, nonNilBytes(site.PasswordEnc), site.CurrencyRate, site.QuotaPerUnit, boolInt(site.UseProxy),
		site.Status, site.LastError, nonNilBytes(site.SessionEnc), nonNilBytes(site.AccessToken), site.TokenType,
		site.LastLogTS, site.UpdatedAt, site.MetaJSON, site.ID)
	return err
}

// UpdateSitePublicMeta stores branding (name / avatar / quota unit) discovered
// without any credentials, so a site that was never logged in still shows its
// real name and icon instead of being dropped.
func (s *Store) UpdateSitePublicMeta(ctx context.Context, id int64, name, avatar string, quotaPerUnit float64) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET
		name=CASE WHEN ?<>'' THEN ? ELSE name END,
		avatar=CASE WHEN ?<>'' THEN ? ELSE avatar END,
		quota_per_unit=CASE WHEN ?>0 THEN ? ELSE quota_per_unit END,
		updated_at=? WHERE id=?`,
		name, name, avatar, avatar, quotaPerUnit, quotaPerUnit, NowISO(), id)
	return err
}

func (s *Store) UpdateSiteAdapter(ctx context.Context, id int64, adapter string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET adapter=?, updated_at=? WHERE id=?`, adapter, NowISO(), id)
	return err
}

func (s *Store) UpdateSitePassword(ctx context.Context, id int64, passwordEnc []byte) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET password_enc=CAST(? AS TEXT), updated_at=? WHERE id=?`,
		nonNilBytes(passwordEnc), NowISO(), id)
	return err
}

func (s *Store) SaveSession(ctx context.Context, id int64, sessionEnc []byte, tokenType string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	// Access tokens live inside the encrypted session blob. Keep the legacy
	// access_token column empty instead of storing a plaintext copy.
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET session_enc=CAST(? AS TEXT), access_token='', token_type=?, updated_at=? WHERE id=?`,
		nonNilBytes(sessionEnc), tokenType, NowISO(), id)
	return err
}

func (s *Store) UpdateSiteAfterLogin(ctx context.Context, id int64, adapter, name, avatar string, quotaPerUnit float64) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET adapter=?, name=CASE WHEN ?<>'' THEN ? ELSE name END,
		avatar=CASE WHEN ?<>'' THEN ? ELSE avatar END,
		quota_per_unit=CASE WHEN ?>0 THEN ? ELSE quota_per_unit END,
		last_login_at=?, status='active', last_error='', updated_at=? WHERE id=?`,
		adapter, name, name, avatar, avatar, quotaPerUnit, quotaPerUnit,
		NowISO(), NowISO(), id)
	return err
}

func (s *Store) UpdateSiteSyncState(ctx context.Context, id int64, status, lastError string, checkinEnabled, checkedIn bool, lastCheckinDay string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET status=?, last_error=?, checkin_enabled=?,
		checked_in_today=?, last_checkin_date=?, last_sync_at=?, updated_at=? WHERE id=?`,
		status, lastError, boolInt(checkinEnabled), boolInt(checkedIn), lastCheckinDay,
		NowISO(), NowISO(), id)
	return err
}

// UpdateSiteLastError leaves account status, log sync watermarks and checkin state intact.
func (s *Store) UpdateSiteLastError(ctx context.Context, id int64, lastError string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `UPDATE sites SET last_error=?, updated_at=? WHERE id=?`, lastError, NowISO(), id)
	return err
}

func (s *Store) GetSite(ctx context.Context, id int64) (*model.Site, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	row := s.executor().QueryRowContext(ctx, siteSelect+` WHERE id=?`, id)
	return scanSite(row)
}

func (s *Store) ListSites(ctx context.Context) ([]model.Site, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, siteSelect+` ORDER BY id ASC`)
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

func (s *Store) DeleteSite(ctx context.Context, id int64) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	tx, err := s.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_runs WHERE site_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sites WHERE id=?`, id); err != nil {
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
	var passwordEnc, sessionEnc, accessToken []byte
	var checkinEnabled, checkedIn, useProxy int
	err := row.Scan(&site.ID, &site.Name, &site.Remark, &site.Avatar, &site.BaseURL,
		&site.Domain, &site.Adapter, &site.Account, &passwordEnc, &site.CurrencyRate,
		&site.QuotaPerUnit, &sessionEnc, &accessToken, &site.TokenType,
		&useProxy, &site.Status, &site.LastError, &checkinEnabled, &checkedIn, &site.LastCheckinDay,
		&site.LastLoginAt, &site.LastSyncAt, &site.LastLogTS, &site.CreatedAt,
		&site.UpdatedAt, &site.MetaJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	site.PasswordEnc, site.SessionEnc, site.AccessToken = passwordEnc, sessionEnc, accessToken
	site.CheckinEnabled = checkinEnabled != 0
	site.CheckedInToday = checkedIn != 0
	site.UseProxy = useProxy != 0
	return &site, nil
}

func (s *Store) SiteCountByStatus(ctx context.Context) (map[string]int, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT status,COUNT(*) FROM sites GROUP BY status`)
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

func (s *Store) BackupSites(ctx context.Context) ([]map[string]any, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	sites, err := s.ListSites(ctx)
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

var DomainOf = store.DomainOf

func (s *Store) DebugCounts(ctx context.Context) (map[string]int, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	out := map[string]int{}
	for _, table := range []string{"sites", "snapshots", "usage_records", "models", "sync_runs"} {
		var n int
		if err := s.executor().QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s`, table)).Scan(&n); err != nil {
			return nil, err
		}
		out[table] = n
	}
	return out, nil
}

// SQLite binds/scans opaque credential bytes; SQL CAST keeps legacy TEXT storage.
func nonNilBytes(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}
