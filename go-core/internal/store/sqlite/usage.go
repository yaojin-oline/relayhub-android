package sqlite

import "context"

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"relayhub/internal/model"
	"strings"
)

func (s *Store) UpdateLastLogTS(ctx context.Context, id int64, ts int64) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	tx, err := s.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sites SET last_log_ts=? WHERE id=?`, ts, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO log_cursors(site_id,watermark_ts,head_ts,backfill_done,pending_slices_json,updated_at)
		VALUES(?,?,?,1,'[]',?)
		ON CONFLICT(site_id) DO UPDATE SET watermark_ts=excluded.watermark_ts, updated_at=excluded.updated_at`,
		id, ts, ts, NowISO()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetLogCursor(ctx context.Context, siteID int64) (*model.LogCursor, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	c := &model.LogCursor{SiteID: siteID}
	var backfillDone int
	var slicesJSON string
	err := s.executor().QueryRowContext(ctx, `SELECT watermark_ts,head_ts,backfill_done,pending_slices_json,cooldown_until,consecutive_429,last_error,updated_at
		FROM log_cursors WHERE site_id=?`, siteID).Scan(
		&c.WatermarkTS, &c.HeadTS, &backfillDone, &slicesJSON,
		&c.CooldownUntil, &c.Consecutive429, &c.LastError, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		var legacyTS int64
		err := s.executor().QueryRowContext(ctx, `SELECT last_log_ts FROM sites WHERE id=?`, siteID).Scan(&legacyTS)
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

func (s *Store) SaveLogCursor(ctx context.Context, c *model.LogCursor) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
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
	tx, err := s.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO log_cursors(site_id,watermark_ts,head_ts,backfill_done,pending_slices_json,cooldown_until,consecutive_429,last_error,updated_at)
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
	if _, err := tx.ExecContext(ctx, `UPDATE sites SET last_log_ts=? WHERE id=?`, c.WatermarkTS, c.SiteID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ResetLogCursor(ctx context.Context, siteID int64) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	return s.SaveLogCursor(ctx, &model.LogCursor{SiteID: siteID})
}

func (s *Store) InsertUsage(ctx context.Context, siteID int64, records []model.UsageRecord) (int, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	if len(records) == 0 {
		return 0, nil
	}
	tx, err := s.beginTx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	reqDupStmt, err := tx.PrepareContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM usage_records
		WHERE site_id=? AND request_id=? AND ts=? AND model=? AND quota=? AND prompt_tokens=? AND completion_tokens=?
		LIMIT 1
	)`)
	if err != nil {
		return 0, err
	}
	defer reqDupStmt.Close()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO usage_records(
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
			if err := reqDupStmt.QueryRowContext(ctx, siteID, r.RequestID, r.TS, r.Model, r.Quota, r.PromptTokens, r.CompletionTokens).Scan(&exists); err != nil {
				return 0, err
			}
			if exists != 0 {
				continue
			}
		}
		res, err := stmt.ExecContext(ctx, siteID, r.ExtID, r.TS, r.Day, r.Model, r.Quota, r.Cost,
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
		if _, err := tx.ExecContext(ctx, `DELETE FROM daily_stats WHERE site_id=? AND day=?`, siteID, day); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO daily_stats(site_id,day,cost,cost_std,requests,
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

func (s *Store) DailyTotals(ctx context.Context, fromDay, toDay string) ([]model.DailyTotal, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT day,COALESCE(SUM(cost),0),COALESCE(SUM(requests),0),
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

func (s *Store) DailyBySite(ctx context.Context, fromDay, toDay string) ([]model.SiteDaily, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT site_id,day,COALESCE(SUM(cost),0),COALESCE(SUM(requests),0),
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

func (s *Store) AllDailyTotals(ctx context.Context) ([]model.DailyTotal, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	return s.DailyTotals(ctx, "0000-01-01", "9999-12-31")
}

func (s *Store) SumCost(ctx context.Context, fromDay, toDay string) (float64, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	var v float64
	err := s.executor().QueryRowContext(ctx, `SELECT COALESCE(SUM(cost),0) FROM daily_stats WHERE day>=? AND day<=?`,
		fromDay, toDay).Scan(&v)
	return v, err
}

func (s *Store) TopModels(ctx context.Context, fromDay, toDay string, limit int) ([]model.ModelUsage, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT model,COALESCE(SUM(cost),0) AS c,COUNT(*),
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

func (s *Store) TopSites(ctx context.Context, fromDay, toDay string, limit int) ([]model.SiteUsage, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT site_id,COALESCE(SUM(cost),0) AS c,COALESCE(SUM(requests),0)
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

func (s *Store) FirstUsageDay(ctx context.Context) (string, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	var day string
	err := s.executor().QueryRowContext(ctx, `SELECT COALESCE(MIN(day),'') FROM daily_stats`).Scan(&day)
	return day, err
}

func (s *Store) Logs(ctx context.Context, filter model.LogFilter) ([]model.LogEntry, int, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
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
	if err := s.executor().QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_records u WHERE `+whereSQL, args...).Scan(&total); err != nil {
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
	rows, err := s.executor().QueryContext(ctx, query, args...)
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

func (s *Store) DistinctLogModels(ctx context.Context) ([]string, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT DISTINCT model FROM usage_records WHERE model<>'' ORDER BY model`)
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
