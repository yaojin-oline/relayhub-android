package service

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relayhub/internal/adapters"
	"relayhub/internal/model"
)

func TestCompute429CooldownCapsAndUsesRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		retry       time.Duration
		consecutive int
		want        time.Duration
	}{
		{0, 1, time.Minute},
		{90 * time.Second, 1, 90 * time.Second},
		{time.Hour, 2, 30 * time.Minute},
	} {
		if got := compute429Cooldown(tc.retry, tc.consecutive); got != tc.want {
			t.Fatalf("compute429Cooldown(%v,%d)=%v, want %v", tc.retry, tc.consecutive, got, tc.want)
		}
	}
}

func TestPaceHostRechecksCooldownAfterQueuedWait(t *testing.T) {
	m := &Manager{hostGates: map[string]*hostGate{}}
	g := m.hostGateFor("relay.example")
	g.mu.Lock()
	g.nextAt = time.Now().Add(30 * time.Millisecond)
	g.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- m.paceHost(context.Background(), "relay.example", false) }()
	time.Sleep(5 * time.Millisecond)
	m.noteHostRateLimit("relay.example", 90*time.Second)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "冷却期") {
			t.Fatalf("queued request ignored newly recorded cooldown: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("paceHost did not return")
	}
	if remaining, ok := m.hostCooldownRemaining("relay.example", false); !ok || remaining < 89*time.Second {
		t.Fatalf("cooldown was truncated: %v %v", remaining, ok)
	}
}

func TestFailedOperationsRecordActualError(t *testing.T) {
	m := newTestManager(t)
	operations := []struct {
		name string
		run  func() error
	}{
		{"login", func() error { return m.LoginAndPrime(context.Background(), 999) }},
		{"sync", func() error { _, err := m.SyncSite(context.Background(), 999, SyncOptions{}); return err }},
		{"models", func() error { _, err := m.SyncModels(context.Background(), 999); return err }},
		{"checkin", func() error { _, err := m.CheckinSite(context.Background(), 999); return err }},
	}
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			err := op.run()
			if err == nil {
				t.Fatal("expected missing site error")
			}
			runs, queryErr := m.store.ListSyncRuns(context.Background(), 1)
			if queryErr != nil {
				t.Fatal(queryErr)
			}
			if len(runs) != 1 || runs[0].Status != "error" || runs[0].Message != err.Error() || runs[0].FinishedAt == "" {
				t.Fatalf("failure incorrectly recorded: %+v", runs)
			}
		})
	}
}

func TestSiteMutationRespectsActiveSync(t *testing.T) {
	m := newTestManager(t)
	site := &model.Site{BaseURL: "https://example.com", Account: "alice", Remark: "original", Status: "active", CurrencyRate: 1, QuotaPerUnit: 500000}
	if _, err := m.store.CreateSite(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	lock := m.siteLock(site.ID)
	lock.Lock()
	defer lock.Unlock()
	if _, err := m.UpdateSite(context.Background(), site.ID, SiteInput{Remark: "overwritten"}); err == nil {
		t.Fatal("update accepted during sync")
	}
	if err := m.DeleteSite(context.Background(), site.ID); err == nil {
		t.Fatal("delete accepted during sync")
	}
	saved, err := m.store.GetSite(context.Background(), site.ID)
	if err != nil || saved == nil || saved.Remark != "original" {
		t.Fatalf("site mutated during sync: %+v, %v", saved, err)
	}
}

func TestReloadSettingsPreservesSecretAndSettingsAreIndependent(t *testing.T) {
	m := newTestManager(t)
	settings := m.Settings()
	settings.Proxy = "http://127.0.0.1:7890"
	if err := m.SaveSettingsWithSecret(context.Background(), settings, "secret-captcha-key", false); err != nil {
		t.Fatal(err)
	}
	if err := m.ReloadSettings(context.Background()); err != nil {
		t.Fatal(err)
	}
	loaded := m.Settings()
	if loaded.CaptchaAPIKey != "secret-captcha-key" || !loaded.CaptchaAPIKeyConfigured {
		t.Fatal("secret lost after reload")
	}
	loaded.ProxyPool[0] = "http://wrong:1234"
	if m.Settings().ProxyPool[0] != settings.Proxy {
		t.Fatal("returned settings alias live state")
	}
	persisted, err := m.store.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if persisted.CaptchaAPIKey != "" || persisted.CaptchaAPIKeyEnc == "" {
		t.Fatal("secret not stored encrypted")
	}
}

func TestProxyRefreshMergesConcurrentSettingsAndPreservesCache(t *testing.T) {
	for _, changeSubscription := range []bool{false, true} {
		t.Run(fmt.Sprint(changeSubscription), func(t *testing.T) {
			m := newTestManager(t)
			started := make(chan struct{})
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				<-release
				fmt.Fprint(w, "http://127.0.0.1:7891")
			}))
			defer srv.Close()
			settings := m.Settings()
			settings.ProxySubscription = srv.URL
			if err := m.SaveSettings(context.Background(), settings); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, _, err := m.RefreshProxyPool(context.Background()); done <- err }()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("refresh did not start")
			}
			latest := m.Settings()
			latest.RequestTimeout = 47
			if changeSubscription {
				latest.ProxySubscription = "https://new.example/sub"
			}
			saveErr := m.SaveSettingsWithSecret(context.Background(), latest, "new-key", false)
			close(release)
			if saveErr != nil {
				t.Fatal(saveErr)
			}
			refreshErr := <-done
			if (refreshErr != nil) != changeSubscription {
				t.Fatalf("unexpected refresh result: %v", refreshErr)
			}
			got := m.Settings()
			if got.RequestTimeout != 47 || got.CaptchaAPIKey != "new-key" || got.ProxySubscription != latest.ProxySubscription {
				t.Fatalf("refresh overwrote concurrent settings: %+v", got)
			}
			if changeSubscription {
				if got.ProxySubContent != "" {
					t.Fatal("stale subscription committed")
				}
				return
			}
			// The settings endpoint omits subscription contents in its response.
			got.ProxySubContent = ""
			got.ProxySubFetchedAt = ""
			if err := m.SaveSettings(context.Background(), got); err != nil {
				t.Fatal(err)
			}
			if m.Settings().ProxySubContent == "" || len(m.Settings().ProxyPool) != 1 {
				t.Fatal("public settings save erased subscription cache")
			}
			if err := m.ReloadSettings(context.Background()); err != nil {
				t.Fatal(err)
			}
			if m.Settings().RequestTimeout != 47 || m.Settings().CaptchaAPIKey != "new-key" {
				t.Fatal("persisted settings differ from live state")
			}
		})
	}
}

func TestCancelledSyncAllDoesNotStartWork(t *testing.T) {
	m := newTestManager(t)
	for i := range 10 {
		site := &model.Site{BaseURL: fmt.Sprintf("https://site%d.example", i), Account: "alice", Status: "active", CurrencyRate: 1, QuotaPerUnit: 500000}
		if _, err := m.store.CreateSite(context.Background(), site); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results := m.SyncAll(ctx, SyncOptions{})
	if len(results) != 10 {
		t.Fatalf("got %d results", len(results))
	}
	for i, r := range results {
		if r.SiteID != int64(i+1) || r.OK || !strings.Contains(r.Message, context.Canceled.Error()) {
			t.Fatalf("bad cancellation result: %+v", r)
		}
	}
	runs, err := m.store.ListSyncRuns(context.Background(), 50)
	if err != nil || len(runs) != 0 {
		t.Fatalf("cancelled sync started work: %+v %v", runs, err)
	}
}

func TestSyncFailsWhenSnapshotCannotBePersisted(t *testing.T) {
	m := newTestManager(t)
	site := &model.Site{BaseURL: "https://snapshot.example", Domain: "snapshot.example", Account: "alice", Status: "active", CurrencyRate: 1, QuotaPerUnit: 500000}
	if _, err := m.store.CreateSite(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	m.hostGates = map[string]*hostGate{}
	adapter := &snapshotFailAdapter{}
	result, syncErr := m.collectWithOverview(context.Background(), site, adapter, &adapters.Overview{
		Balance: math.NaN(), Quota: 1, UsedQuota: 1,
	}, SyncOptions{})
	if syncErr == nil || !strings.Contains(syncErr.Error(), "保存站点") {
		t.Fatalf("snapshot failure was hidden: result=%+v err=%v", result, syncErr)
	}
	if result != nil && result.OK {
		t.Fatalf("failed snapshot reported success: %+v", result)
	}
}

type snapshotFailAdapter struct{}

func (*snapshotFailAdapter) Name() string { return "newapi" }
func (*snapshotFailAdapter) Login(context.Context, string, string) (*adapters.LoginResult, error) {
	return nil, nil
}
func (*snapshotFailAdapter) FetchOverview(context.Context) (*adapters.Overview, error) {
	return nil, nil
}
func (*snapshotFailAdapter) FetchTotals(context.Context) (*adapters.Totals, error) {
	return &adapters.Totals{}, nil
}
func (*snapshotFailAdapter) FetchCheckin(context.Context) (*adapters.CheckinStatus, error) {
	return &adapters.CheckinStatus{}, nil
}
func (*snapshotFailAdapter) DoCheckin(context.Context) (*adapters.CheckinResult, error) {
	return &adapters.CheckinResult{}, nil
}
func (*snapshotFailAdapter) FetchLogs(context.Context, int64, int64, int, int) ([]adapters.LogEntry, error) {
	return nil, nil
}
func (*snapshotFailAdapter) FetchModels(context.Context) ([]adapters.PriceEntry, error) {
	return nil, nil
}
func (*snapshotFailAdapter) ChangePassword(context.Context, string, string) error { return nil }
func (*snapshotFailAdapter) ExportSession() (string, error)                       { return "", nil }
func (*snapshotFailAdapter) Close()                                               {}
func (*snapshotFailAdapter) FetchLogWindow(context.Context, adapters.LogWindowRequest) (*adapters.LogWindowResult, error) {
	return &adapters.LogWindowResult{NextPage: 1}, nil
}
