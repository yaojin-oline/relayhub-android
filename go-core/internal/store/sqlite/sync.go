package sqlite

import "context"

import (
	"database/sql"
	"relayhub/internal/model"
)

func (s *Store) PruneSyncRuns(ctx context.Context, beforeISO string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `DELETE FROM sync_runs WHERE started_at < ?`, beforeISO)
	return err
}

func (s *Store) StartSyncRun(ctx context.Context, kind string, siteID *int64) (int64, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	res, err := s.executor().ExecContext(ctx, `INSERT INTO sync_runs(site_id,kind,status,started_at) VALUES(?,?, 'running',?)`,
		siteID, kind, NowISO())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FinishSyncRun(ctx context.Context, id int64, status, message string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `UPDATE sync_runs SET status=?,message=?,finished_at=? WHERE id=?`,
		status, truncate(message, 2000), NowISO(), id)
	return err
}

func (s *Store) ListSyncRuns(ctx context.Context, limit int) ([]model.SyncRun, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.executor().QueryContext(ctx, `SELECT id,site_id,kind,status,message,started_at,COALESCE(finished_at,'')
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
