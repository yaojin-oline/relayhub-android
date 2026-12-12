package sqlite

import "context"

import (
	"relayhub/internal/model"
)

func (s *Store) InsertSnapshot(ctx context.Context, snap *model.Snapshot) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	res, err := s.executor().ExecContext(ctx, `INSERT INTO snapshots(site_id,ts,balance,balance_cny,quota,used_quota,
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

func (s *Store) LatestSnapshots(ctx context.Context) (map[int64]model.Snapshot, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	return s.latestSnapshots(ctx, false, 0)
}

// LatestSnapshot only reads the requested site's newest snapshot.
func (s *Store) LatestSnapshot(ctx context.Context, siteID int64) (*model.Snapshot, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	snaps, err := s.latestSnapshots(ctx, true, siteID)
	if err != nil {
		return nil, err
	}
	if snap, ok := snaps[siteID]; ok {
		return &snap, nil
	}
	return nil, nil
}

func (s *Store) latestSnapshots(ctx context.Context, single bool, siteID int64) (map[int64]model.Snapshot, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	query := `SELECT s.* FROM snapshots s
		JOIN sites t ON s.id=(SELECT id FROM snapshots WHERE site_id=t.id ORDER BY id DESC LIMIT 1)`
	var args []any
	if single {
		query = `SELECT * FROM snapshots WHERE site_id=? ORDER BY id DESC LIMIT 1`
		args = append(args, siteID)
	}
	rows, err := s.executor().QueryContext(ctx, query, args...)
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

func (s *Store) PruneSnapshots(ctx context.Context, beforeISO string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx, `DELETE FROM snapshots WHERE ts < ?`, beforeISO)
	return err
}
