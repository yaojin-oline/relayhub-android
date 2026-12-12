// Package store defines the shared contract for independent storage drivers.
package store

import (
	"context"
	"errors"
	"fmt"
	"relayhub/internal/model"
	"sync"
	"time"
)

// Store keeps the existing methods flat. Context cancellation, return values,
// ordering and atomic writes are part of the contract for every driver.
// WithTx callbacks use the supplied Store and must not retain it or use it
// concurrently. Nested transactions must not commit their parent.
type Store interface {
	CreateNotifyChallenge(ctx context.Context, id string, userID int64, channel, address, code string, now time.Time) error
	RevokeNotifyChallenge(ctx context.Context, userID int64, channel string, now time.Time) error
	VerifyNotifyCode(ctx context.Context, channel, id, code, address, group, actor string, userID int64, now time.Time) (int64, error)
	NotifyBindings(ctx context.Context, userID int64) ([]model.NotifyBinding, error)
	UnbindNotify(ctx context.Context, userID int64, channel string, now time.Time) error
	ReserveNotification(ctx context.Context, n model.Notification, cfg model.Settings, now time.Time) (string, error)
	DueNotifications(ctx context.Context, now time.Time) ([]NotifyDelivery, error)
	DeliveryStillBound(ctx context.Context, d NotifyDelivery) (bool, error)
	FinishNotification(ctx context.Context, id int64, status, reason string, attempts int, next time.Time) error
	RememberQQReply(ctx context.Context, address, group, msgID string, expires time.Time) error
	ReserveQQReply(ctx context.Context, d *NotifyDelivery, now time.Time) error
	InsertSnapshot(ctx context.Context, snap *model.Snapshot) error
	LatestSnapshots(ctx context.Context) (map[int64]model.Snapshot, error)
	LatestSnapshot(ctx context.Context, siteID int64) (*model.Snapshot, error)
	PruneSnapshots(ctx context.Context, beforeISO string) error
	Close(ctx context.Context) error
	GetSettings(ctx context.Context) (model.Settings, error)
	SaveSettings(ctx context.Context, settings model.Settings) error
	GetKV(ctx context.Context, key string) (string, bool)
	SetKV(ctx context.Context, key, value string) error
	ReplaceModels(ctx context.Context, siteID int64, models []model.ModelPrice) error
	CountModels(ctx context.Context) (int, error)
	HasSiteModels(ctx context.Context, siteID int64) (bool, error)
	ListModels(ctx context.Context) ([]ModelRow, error)
	ModelPerfStats(ctx context.Context, sinceTS int64) ([]ModelPerfRow, error)
	ModelUsageHourlyStats(ctx context.Context, sinceTS int64) ([]ModelHourlyPerfRow, error)
	WithTx(ctx context.Context, fn func(Store) error) error
	CreateSite(ctx context.Context, site *model.Site) (int64, error)
	UpdateSite(ctx context.Context, site *model.Site) error
	UpdateSitePublicMeta(ctx context.Context, id int64, name, avatar string, quotaPerUnit float64) error
	UpdateSiteAdapter(ctx context.Context, id int64, adapter string) error
	UpdateSitePassword(ctx context.Context, id int64, passwordEnc []byte) error
	SaveSession(ctx context.Context, id int64, sessionEnc []byte, tokenType string) error
	UpdateSiteAfterLogin(ctx context.Context, id int64, adapter, name, avatar string, quotaPerUnit float64) error
	UpdateSiteSyncState(ctx context.Context, id int64, status, lastError string, checkinEnabled, checkedIn bool, lastCheckinDay string) error
	UpdateSiteLastError(ctx context.Context, id int64, lastError string) error
	GetSite(ctx context.Context, id int64) (*model.Site, error)
	ListSites(ctx context.Context) ([]model.Site, error)
	DeleteSite(ctx context.Context, id int64) error
	SiteCountByStatus(ctx context.Context) (map[string]int, error)
	BackupSites(ctx context.Context) ([]map[string]any, error)
	DebugCounts(ctx context.Context) (map[string]int, error)
	PruneSyncRuns(ctx context.Context, beforeISO string) error
	StartSyncRun(ctx context.Context, kind string, siteID *int64) (int64, error)
	FinishSyncRun(ctx context.Context, id int64, status, message string) error
	ListSyncRuns(ctx context.Context, limit int) ([]model.SyncRun, error)
	UpdateLastLogTS(ctx context.Context, id int64, ts int64) error
	GetLogCursor(ctx context.Context, siteID int64) (*model.LogCursor, error)
	SaveLogCursor(ctx context.Context, c *model.LogCursor) error
	ResetLogCursor(ctx context.Context, siteID int64) error
	InsertUsage(ctx context.Context, siteID int64, records []model.UsageRecord) (int, error)
	DailyTotals(ctx context.Context, fromDay, toDay string) ([]model.DailyTotal, error)
	DailyBySite(ctx context.Context, fromDay, toDay string) ([]model.SiteDaily, error)
	AllDailyTotals(ctx context.Context) ([]model.DailyTotal, error)
	SumCost(ctx context.Context, fromDay, toDay string) (float64, error)
	TopModels(ctx context.Context, fromDay, toDay string, limit int) ([]model.ModelUsage, error)
	TopSites(ctx context.Context, fromDay, toDay string, limit int) ([]model.SiteUsage, error)
	FirstUsageDay(ctx context.Context) (string, error)
	Logs(ctx context.Context, filter model.LogFilter) ([]model.LogEntry, int, error)
	DistinctLogModels(ctx context.Context) ([]string, error)
}

type Options struct {
	Driver          string // Empty selects SQLite. Import its package to register it.
	Path            string
	QueryTimeout    time.Duration // Zero selects 10 seconds.
	VacuumEnabled   bool          // Off by default. Runs only while this store is idle.
	VacuumIdleAfter time.Duration // Zero selects 5 minutes.
}

var ErrBindingCode = errors.New("绑定码无效、过期、已撤销或尝试过多")
var ErrBindingRate = errors.New("尝试过于频繁，请稍后再试")
var ErrBindingConflict = errors.New("该通知对象已绑定其他用户")
var ErrQQReplyUnavailable = errors.New("等待用户消息以获得被动回复凭据")
var ErrDriverUnavailable = errors.New("storage driver unavailable")

type Opener func(context.Context, Options) (Store, error)

var drivers = struct {
	sync.RWMutex
	open map[string]Opener
}{open: map[string]Opener{}}

// Register is called by driver packages at init. Repeated registration is a
// configuration error; drivers remain peers and service never imports them.
func Register(name string, open Opener) {
	drivers.Lock()
	defer drivers.Unlock()
	if name == "" || open == nil || drivers.open[name] != nil {
		panic("invalid storage driver registration: " + name)
	}
	drivers.open[name] = open
}

func Open(ctx context.Context, options Options) (Store, error) {
	if options.Driver == "" {
		options.Driver = "sqlite"
	}
	drivers.RLock()
	open := drivers.open[options.Driver]
	drivers.RUnlock()
	if open == nil {
		return nil, fmt.Errorf("%w: %s", ErrDriverUnavailable, options.Driver)
	}
	return open(ctx, options)
}
