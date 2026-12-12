package service

import (
	"context"
	"reflect"
	"relayhub/internal/model"
	"relayhub/internal/store"
	"testing"
	"time"
)

// All methods are implemented explicitly: unexpected persistence calls fail the
// test immediately instead of silently falling through a nil embedded interface.
type memoryStore struct {
	sites     map[int64]model.Site
	snapshots map[int64]model.Snapshot
	logs      []model.LogEntry
	seen      context.Context
}

var _ store.Store = (*memoryStore)(nil)

func (m *memoryStore) Close(context.Context) error { return nil }
func (m *memoryStore) GetSite(ctx context.Context, id int64) (*model.Site, error) {
	m.seen = ctx
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, ok := m.sites[id]
	if !ok {
		return nil, nil
	}
	return &s, nil
}
func (m *memoryStore) ListSites(ctx context.Context) ([]model.Site, error) {
	m.seen = ctx
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []model.Site
	for _, s := range m.sites {
		out = append(out, s)
	}
	return out, nil
}
func (m *memoryStore) LatestSnapshot(ctx context.Context, id int64) (*model.Snapshot, error) {
	m.seen = ctx
	s, ok := m.snapshots[id]
	if !ok {
		return nil, nil
	}
	return &s, nil
}
func (m *memoryStore) LatestSnapshots(ctx context.Context) (map[int64]model.Snapshot, error) {
	m.seen = ctx
	return m.snapshots, nil
}
func (m *memoryStore) DeleteSite(ctx context.Context, id int64) error {
	m.seen = ctx
	delete(m.sites, id)
	delete(m.snapshots, id)
	return ctx.Err()
}
func (m *memoryStore) Logs(ctx context.Context, f model.LogFilter) ([]model.LogEntry, int, error) {
	m.seen = ctx
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	var out []model.LogEntry
	for _, l := range m.logs {
		if f.SiteID == 0 || l.SiteID == f.SiteID {
			out = append(out, l)
		}
	}
	return out, len(out), nil
}

func TestServiceSiteViewsWithMemoryStore(t *testing.T) {
	st := &memoryStore{sites: map[int64]model.Site{7: {ID: 7, Name: "memory", PasswordEnc: []byte("opaque"), SessionEnc: []byte("opaque")}}, snapshots: map[int64]model.Snapshot{7: {SiteID: 7, BalanceCNY: 12}}}
	m := New(st)
	ctx := context.WithValue(context.Background(), struct{}{}, "request")
	views, err := m.ListSiteViews(ctx)
	if err != nil || len(views) != 1 || views[0].Name != "memory" || views[0].BalanceCNY != 12 || !views[0].HasPassword || !views[0].HasSession {
		t.Fatalf("bad views: %+v %v", views, err)
	}
	if st.seen != ctx {
		t.Fatal("context lost")
	}
	view, err := m.GetSiteView(ctx, 7)
	if err != nil || view.ID != 7 || view.Latest == nil {
		t.Fatalf("bad view: %+v %v", view, err)
	}
}
func TestServiceLogsWithMemoryStore(t *testing.T) {
	st := &memoryStore{logs: []model.LogEntry{{ID: 1, SiteID: 7}, {ID: 2, SiteID: 8}}}
	m := New(st)
	ctx := context.Background()
	got, total, err := m.Logs(ctx, model.LogFilter{SiteID: 7})
	if err != nil || total != 1 || !reflect.DeepEqual(got, st.logs[:1]) {
		t.Fatalf("bad logs: %+v %d %v", got, total, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := m.Logs(cancelled, model.LogFilter{}); err != context.Canceled {
		t.Fatal("cancellation lost")
	}
}
func TestServiceDeleteWithMemoryStore(t *testing.T) {
	st := &memoryStore{sites: map[int64]model.Site{7: {ID: 7}}, snapshots: map[int64]model.Snapshot{7: {SiteID: 7}}}
	m := New(st)
	ctx := context.Background()
	if err := m.DeleteSite(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if len(st.sites) != 0 || len(st.snapshots) != 0 || st.seen != ctx {
		t.Fatal("deletion not delegated")
	}
}

func (m *memoryStore) CreateNotifyChallenge(ctx context.Context, id string, userID int64, channel, address, code string, now time.Time) error {
	panic("unexpected mock call: CreateNotifyChallenge")
}
func (m *memoryStore) RevokeNotifyChallenge(ctx context.Context, userID int64, channel string, now time.Time) error {
	panic("unexpected mock call: RevokeNotifyChallenge")
}
func (m *memoryStore) VerifyNotifyCode(ctx context.Context, channel, id, code, address, group, actor string, userID int64, now time.Time) (int64, error) {
	panic("unexpected mock call: VerifyNotifyCode")
}
func (m *memoryStore) NotifyBindings(ctx context.Context, userID int64) ([]model.NotifyBinding, error) {
	panic("unexpected mock call: NotifyBindings")
}
func (m *memoryStore) UnbindNotify(ctx context.Context, userID int64, channel string, now time.Time) error {
	panic("unexpected mock call: UnbindNotify")
}
func (m *memoryStore) ReserveNotification(ctx context.Context, n model.Notification, cfg model.Settings, now time.Time) (string, error) {
	panic("unexpected mock call: ReserveNotification")
}
func (m *memoryStore) DueNotifications(ctx context.Context, now time.Time) ([]store.NotifyDelivery, error) {
	panic("unexpected mock call: DueNotifications")
}
func (m *memoryStore) DeliveryStillBound(ctx context.Context, d store.NotifyDelivery) (bool, error) {
	panic("unexpected mock call: DeliveryStillBound")
}
func (m *memoryStore) FinishNotification(ctx context.Context, id int64, status, reason string, attempts int, next time.Time) error {
	panic("unexpected mock call: FinishNotification")
}
func (m *memoryStore) RememberQQReply(ctx context.Context, address, group, msgID string, expires time.Time) error {
	panic("unexpected mock call: RememberQQReply")
}
func (m *memoryStore) ReserveQQReply(ctx context.Context, d *store.NotifyDelivery, now time.Time) error {
	panic("unexpected mock call: ReserveQQReply")
}
func (m *memoryStore) InsertSnapshot(ctx context.Context, snap *model.Snapshot) error {
	panic("unexpected mock call: InsertSnapshot")
}
func (m *memoryStore) PruneSnapshots(ctx context.Context, beforeISO string) error {
	panic("unexpected mock call: PruneSnapshots")
}
func (m *memoryStore) GetSettings(ctx context.Context) (model.Settings, error) {
	panic("unexpected mock call: GetSettings")
}
func (m *memoryStore) SaveSettings(ctx context.Context, settings model.Settings) error {
	panic("unexpected mock call: SaveSettings")
}
func (m *memoryStore) GetKV(ctx context.Context, key string) (string, bool) {
	panic("unexpected mock call: GetKV")
}
func (m *memoryStore) SetKV(ctx context.Context, key, value string) error {
	panic("unexpected mock call: SetKV")
}
func (m *memoryStore) ReplaceModels(ctx context.Context, siteID int64, models []model.ModelPrice) error {
	panic("unexpected mock call: ReplaceModels")
}
func (m *memoryStore) CountModels(ctx context.Context) (int, error) {
	panic("unexpected mock call: CountModels")
}
func (m *memoryStore) HasSiteModels(ctx context.Context, siteID int64) (bool, error) {
	panic("unexpected mock call: HasSiteModels")
}
func (m *memoryStore) ListModels(ctx context.Context) ([]store.ModelRow, error) {
	panic("unexpected mock call: ListModels")
}
func (m *memoryStore) ModelPerfStats(ctx context.Context, sinceTS int64) ([]store.ModelPerfRow, error) {
	panic("unexpected mock call: ModelPerfStats")
}
func (m *memoryStore) ModelUsageHourlyStats(ctx context.Context, sinceTS int64) ([]store.ModelHourlyPerfRow, error) {
	panic("unexpected mock call: ModelUsageHourlyStats")
}
func (m *memoryStore) WithTx(ctx context.Context, fn func(store.Store) error) error {
	panic("unexpected mock call: WithTx")
}
func (m *memoryStore) CreateSite(ctx context.Context, site *model.Site) (int64, error) {
	panic("unexpected mock call: CreateSite")
}
func (m *memoryStore) UpdateSite(ctx context.Context, site *model.Site) error {
	panic("unexpected mock call: UpdateSite")
}
func (m *memoryStore) UpdateSitePublicMeta(ctx context.Context, id int64, name, avatar string, quotaPerUnit float64) error {
	panic("unexpected mock call: UpdateSitePublicMeta")
}
func (m *memoryStore) UpdateSiteAdapter(ctx context.Context, id int64, adapter string) error {
	panic("unexpected mock call: UpdateSiteAdapter")
}
func (m *memoryStore) UpdateSitePassword(ctx context.Context, id int64, passwordEnc []byte) error {
	panic("unexpected mock call: UpdateSitePassword")
}
func (m *memoryStore) SaveSession(ctx context.Context, id int64, sessionEnc []byte, tokenType string) error {
	panic("unexpected mock call: SaveSession")
}
func (m *memoryStore) UpdateSiteAfterLogin(ctx context.Context, id int64, adapter, name, avatar string, quotaPerUnit float64) error {
	panic("unexpected mock call: UpdateSiteAfterLogin")
}
func (m *memoryStore) UpdateSiteSyncState(ctx context.Context, id int64, status, lastError string, checkinEnabled, checkedIn bool, lastCheckinDay string) error {
	panic("unexpected mock call: UpdateSiteSyncState")
}
func (m *memoryStore) UpdateSiteLastError(ctx context.Context, id int64, lastError string) error {
	panic("unexpected mock call: UpdateSiteLastError")
}
func (m *memoryStore) SiteCountByStatus(ctx context.Context) (map[string]int, error) {
	panic("unexpected mock call: SiteCountByStatus")
}
func (m *memoryStore) BackupSites(ctx context.Context) ([]map[string]any, error) {
	panic("unexpected mock call: BackupSites")
}
func (m *memoryStore) DebugCounts(ctx context.Context) (map[string]int, error) {
	panic("unexpected mock call: DebugCounts")
}
func (m *memoryStore) PruneSyncRuns(ctx context.Context, beforeISO string) error {
	panic("unexpected mock call: PruneSyncRuns")
}
func (m *memoryStore) StartSyncRun(ctx context.Context, kind string, siteID *int64) (int64, error) {
	panic("unexpected mock call: StartSyncRun")
}
func (m *memoryStore) FinishSyncRun(ctx context.Context, id int64, status, message string) error {
	panic("unexpected mock call: FinishSyncRun")
}
func (m *memoryStore) ListSyncRuns(ctx context.Context, limit int) ([]model.SyncRun, error) {
	panic("unexpected mock call: ListSyncRuns")
}
func (m *memoryStore) UpdateLastLogTS(ctx context.Context, id int64, ts int64) error {
	panic("unexpected mock call: UpdateLastLogTS")
}
func (m *memoryStore) GetLogCursor(ctx context.Context, siteID int64) (*model.LogCursor, error) {
	panic("unexpected mock call: GetLogCursor")
}
func (m *memoryStore) SaveLogCursor(ctx context.Context, c *model.LogCursor) error {
	panic("unexpected mock call: SaveLogCursor")
}
func (m *memoryStore) ResetLogCursor(ctx context.Context, siteID int64) error {
	panic("unexpected mock call: ResetLogCursor")
}
func (m *memoryStore) InsertUsage(ctx context.Context, siteID int64, records []model.UsageRecord) (int, error) {
	panic("unexpected mock call: InsertUsage")
}
func (m *memoryStore) DailyTotals(ctx context.Context, fromDay, toDay string) ([]model.DailyTotal, error) {
	panic("unexpected mock call: DailyTotals")
}
func (m *memoryStore) DailyBySite(ctx context.Context, fromDay, toDay string) ([]model.SiteDaily, error) {
	panic("unexpected mock call: DailyBySite")
}
func (m *memoryStore) AllDailyTotals(ctx context.Context) ([]model.DailyTotal, error) {
	panic("unexpected mock call: AllDailyTotals")
}
func (m *memoryStore) SumCost(ctx context.Context, fromDay, toDay string) (float64, error) {
	panic("unexpected mock call: SumCost")
}
func (m *memoryStore) TopModels(ctx context.Context, fromDay, toDay string, limit int) ([]model.ModelUsage, error) {
	panic("unexpected mock call: TopModels")
}
func (m *memoryStore) TopSites(ctx context.Context, fromDay, toDay string, limit int) ([]model.SiteUsage, error) {
	panic("unexpected mock call: TopSites")
}
func (m *memoryStore) FirstUsageDay(ctx context.Context) (string, error) {
	panic("unexpected mock call: FirstUsageDay")
}
func (m *memoryStore) DistinctLogModels(ctx context.Context) ([]string, error) {
	panic("unexpected mock call: DistinctLogModels")
}
