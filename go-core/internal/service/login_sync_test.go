package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	_ "relayhub/internal/store/sqlite"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/secure"
	"relayhub/internal/store"
)

type mockRelayServer struct {
	srv         *httptest.Server
	mu          sync.Mutex
	password    string
	balance     float64
	quota       float64
	usedQuota   float64
	checkedIn   bool
	rangeLimit  bool
	loginCount  atomic.Int32
	modelsCount atomic.Int32
	logsCount   atomic.Int32
	onLoginWait func()
}

func newMockRelayServer(t *testing.T) *mockRelayServer {
	t.Helper()
	m := &mockRelayServer{
		password:  "secret123",
		balance:   9.5,
		quota:     4_750_000,
		usedQuota: 250_000,
		checkedIn: false,
	}
	authed := func(r *http.Request) bool {
		if c, err := r.Cookie("session"); err == nil && c.Value == "mock-session" {
			return true
		}
		return r.Header.Get("Authorization") == "Bearer mock-token"
	}
	nowTS := time.Now().Unix()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Mock Relay Site</title></head><body>ok</body></html>`))
	})
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`))
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"system_name":            "Mock Relay Site",
				"logo":                   "/favicon.ico",
				"quota_per_unit":         500000,
				"checkin_enabled":        true,
				"password_login_enabled": true,
			},
		})
	})
	mux.HandleFunc("/api/user/login", func(w http.ResponseWriter, r *http.Request) {
		if m.onLoginWait != nil {
			m.onLoginWait()
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		pwd := m.password
		q := m.quota
		uq := m.usedQuota
		m.mu.Unlock()
		if body["username"] != "alice" || body["password"] != pwd {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "用户名或密码错误"})
			return
		}
		m.loginCount.Add(1)
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "mock-session", Path: "/"})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"access_token": "mock-token",
				"token_type":   "Bearer",
				"user": map[string]any{
					"username": "alice", "display_name": "Alice",
					"group": "default", "quota": q, "used_quota": uq, "request_count": 3,
				},
			},
		})
	})
	mux.HandleFunc("/api/user/self", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "Unauthorized"})
			return
		}
		m.mu.Lock()
		q := m.quota
		uq := m.usedQuota
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"username": "alice", "display_name": "Alice",
				"group": "default", "quota": q, "used_quota": uq, "request_count": 3,
			},
		})
	})
	mux.HandleFunc("/api/user/checkin", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		ci := m.checkedIn
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"enabled": true,
				"stats":   map[string]any{"checked_in_today": ci, "total_checkins": 5, "total_quota": 500000},
			},
		})
	})
	mux.HandleFunc("/api/log/self/stat", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"quota": 250000},
		})
	})
	mux.HandleFunc("/api/log/self", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		m.logsCount.Add(1)
		m.mu.Lock()
		rl := m.rangeLimit
		m.mu.Unlock()
		startTS := r.URL.Query().Get("start_timestamp")
		if rl && startTS != "" && startTS != "0" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "The time range cannot exceed 7 days"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"total": 2,
				"items": []map[string]any{
					{
						"id": 101, "created_at": nowTS - 120, "model_name": "[Claude]claude-sonnet-4",
						"quota": 150000, "prompt_tokens": 1000, "completion_tokens": 500,
						"token_name": "default", "request_id": "req-101",
					},
					{
						"id": 102, "created_at": nowTS - 60, "model_name": "gpt-4o",
						"quota": 100000, "prompt_tokens": 800, "completion_tokens": 400,
						"token_name": "default", "request_id": "req-102",
					},
				},
			},
		})
	})
	mux.HandleFunc("/api/pricing", func(w http.ResponseWriter, r *http.Request) {
		m.modelsCount.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success":     true,
			"group_ratio": map[string]any{"default": 1},
			"data": []map[string]any{
				{"model_name": "[Claude]claude-sonnet-4", "quota_type": 0, "model_ratio": 1.5, "completion_ratio": 5},
				{"model_name": "gpt-4o", "quota_type": 0, "model_ratio": 1.25, "completion_ratio": 4},
			},
		})
	})

	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), store.Options{Path: filepath.Join(dir, "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close(context.Background()) })
	keyring, err := secure.LoadKeyring(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(context.Background(), st, keyring, dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAddSiteImmediatelySyncsOverviewLogsModelsAndCheckin(t *testing.T) {
	relay := newMockRelayServer(t)
	relay.checkedIn = true
	m := newTestManager(t)

	view, warning, err := m.AddSite(context.Background(), SiteInput{
		BaseURL:  relay.srv.URL,
		Account:  "alice",
		Password: "secret123",
	})
	if err != nil {
		t.Fatalf("AddSite failed: %v", err)
	}
	if warning != "" {
		t.Fatalf("unexpected warning: %q", warning)
	}
	if view == nil || view.Status != "active" {
		t.Fatalf("unexpected site view: %+v", view)
	}
	if view.LastLoginAt == "" || view.LastSyncAt == "" {
		t.Fatalf("expected last_login_at and last_sync_at set immediately, got login=%q sync=%q", view.LastLoginAt, view.LastSyncAt)
	}
	if view.BalanceCNY <= 0 || view.TodayUsedCNY <= 0 {
		t.Fatalf("expected non-zero balance & today_used immediately, got balance=%v today=%v", view.BalanceCNY, view.TodayUsedCNY)
	}
	if !view.CheckinEnabled || !view.CheckedInToday {
		t.Fatalf("expected checkin status synced immediately, got enabled=%v checked=%v", view.CheckinEnabled, view.CheckedInToday)
	}

	logs, total, err := m.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 20})
	if err != nil || total != 2 || len(logs) != 2 {
		t.Fatalf("expected 2 usage logs immediately, got total=%d len=%d err=%v", total, len(logs), err)
	}
	plaza, err := m.PlazaPricing(context.Background())
	if err != nil || len(plaza.Data) != 2 {
		t.Fatalf("expected 2 models in plaza immediately, got len=%d err=%v", len(plaza.Data), err)
	}
}

func TestAddSiteWithBearerTokenImmediatelySyncsAllData(t *testing.T) {
	relay := newMockRelayServer(t)
	m := newTestManager(t)

	view, warning, err := m.AddSite(context.Background(), SiteInput{
		BaseURL:     relay.srv.URL,
		Account:     "alice",
		AccessToken: "Bearer mock-token",
	})
	if err != nil {
		t.Fatalf("AddSite token failed: %v", err)
	}
	if warning != "" {
		t.Fatalf("unexpected warning: %q", warning)
	}
	if view.LastLoginAt == "" || view.LastSyncAt == "" || view.Name != "Mock Relay Site" {
		t.Fatalf("expected branding & login/sync timestamps populated, got %+v", view)
	}
	if ok, err := m.store.HasSiteModels(context.Background(), view.ID); err != nil || !ok {
		t.Fatalf("expected models synced for token login, ok=%v err=%v", ok, err)
	}
	if _, total, err := m.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 10}); err != nil || total != 2 {
		t.Fatalf("expected 2 logs for token login, total=%d err=%v", total, err)
	}
}

func TestUpdateSiteImmediatelyReLoginsAndSyncs(t *testing.T) {
	relay := newMockRelayServer(t)
	m := newTestManager(t)

	// Add with wrong password first so site lands in error state with no data.
	view, warning, err := m.AddSite(context.Background(), SiteInput{
		BaseURL:  relay.srv.URL,
		Account:  "alice",
		Password: "wrong",
	})
	if err != nil {
		t.Fatalf("AddSite failed: %v", err)
	}
	if warning == "" || view.Status != "error" {
		t.Fatalf("expected initial login error, got warning=%q status=%q", warning, view.Status)
	}

	// Fix password via UpdateSite ("保存站点"): should immediately login & sync.
	updated, err := m.UpdateSite(context.Background(), view.ID, SiteInput{
		BaseURL:  relay.srv.URL,
		Account:  "alice",
		Password: "secret123",
	})
	if err != nil {
		t.Fatalf("UpdateSite failed: %v", err)
	}
	if updated.Status != "active" || updated.LastError != "" {
		t.Fatalf("expected active status after save, got status=%q err=%q", updated.Status, updated.LastError)
	}
	if updated.BalanceCNY <= 0 || updated.LastSyncAt == "" {
		t.Fatalf("expected immediate balance and last_sync_at after save, got %+v", updated)
	}
	if ok, err := m.store.HasSiteModels(context.Background(), updated.ID); err != nil || !ok {
		t.Fatalf("expected models synced on UpdateSite, ok=%v err=%v", ok, err)
	}
	if _, total, err := m.Logs(context.Background(), model.LogFilter{SiteID: updated.ID, Page: 1, Size: 10}); err != nil || total != 2 {
		t.Fatalf("expected logs synced on UpdateSite, total=%d err=%v", total, err)
	}

	// Remark-only update should not trigger an extra login.
	beforeLogins := relay.loginCount.Load()
	remarkUpdated, err := m.UpdateSite(context.Background(), view.ID, SiteInput{Remark: "主力站"})
	if err != nil {
		t.Fatalf("remark update failed: %v", err)
	}
	if remarkUpdated.Remark != "主力站" {
		t.Fatalf("remark = %q", remarkUpdated.Remark)
	}
	if afterLogins := relay.loginCount.Load(); afterLogins != beforeLogins {
		t.Fatalf("remark-only save should not re-login: before=%d after=%d", beforeLogins, afterLogins)
	}
}

func TestAddSitesSyncsEachSiteImmediatelyUponItsOwnLogin(t *testing.T) {
	fastRelay := newMockRelayServer(t)
	slowRelay := newMockRelayServer(t)

	slowEntered := make(chan struct{})
	releaseSlow := make(chan struct{})
	var waitOnce sync.Once
	slowRelay.onLoginWait = func() {
		waitOnce.Do(func() {
			close(slowEntered)
			<-releaseSlow
		})
	}

	m := newTestManager(t)
	doneCh := make(chan []BulkSiteResult, 1)
	go func() {
		doneCh <- m.AddSites(context.Background(), []SiteInput{
			{BaseURL: fastRelay.srv.URL, Account: "alice", Password: "secret123"},
			{BaseURL: slowRelay.srv.URL, Account: "alice", Password: "secret123"},
		}, 2)
	}()

	// Wait until slowRelay is actively blocked inside login, then poll DB for fastRelay's synced data.
	<-slowEntered
	deadline := time.Now().Add(5 * time.Second)
	var fastSynced *SiteView
	for time.Now().Before(deadline) {
		views, err := m.ListSiteViews(context.Background())
		if err == nil {
			for i := range views {
				if strings.HasPrefix(views[i].BaseURL, fastRelay.srv.URL) && views[i].LastSyncAt != "" {
					v := views[i]
					fastSynced = &v
					break
				}
			}
		}
		if fastSynced != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if fastSynced == nil {
		close(releaseSlow)
		t.Fatal("fast site was not synced while slow site was still logging in")
	}
	if fastSynced.BalanceCNY <= 0 {
		close(releaseSlow)
		t.Fatalf("fast site balance missing while slow site still logging in: %+v", fastSynced)
	}
	if ok, _ := m.store.HasSiteModels(context.Background(), fastSynced.ID); !ok {
		close(releaseSlow)
		t.Fatal("fast site models missing while slow site still logging in")
	}
	if _, total, _ := m.Logs(context.Background(), model.LogFilter{SiteID: fastSynced.ID, Page: 1, Size: 10}); total != 2 {
		close(releaseSlow)
		t.Fatalf("fast site logs missing while slow site still logging in: total=%d", total)
	}

	close(releaseSlow)
	results := <-doneCh
	if len(results) != 2 || !results[0].OK || !results[1].OK {
		t.Fatalf("unexpected bulk results: %+v", results)
	}
	for _, r := range results {
		if r.Site == nil || r.Site.LastSyncAt == "" {
			t.Fatalf("expected synced site view for result %+v", r)
		}
		if ok, _ := m.store.HasSiteModels(context.Background(), r.SiteID); !ok {
			t.Fatalf("expected models synced for site %d", r.SiteID)
		}
	}
}

func TestFetchLogsRetriesWithoutStartTimestampOnRangeLimit(t *testing.T) {
	relay := newMockRelayServer(t)
	relay.rangeLimit = true
	m := newTestManager(t)

	view, warning, err := m.AddSite(context.Background(), SiteInput{
		BaseURL:  relay.srv.URL,
		Account:  "alice",
		Password: "secret123",
	})
	if err != nil {
		t.Fatalf("AddSite failed: %v", err)
	}
	if warning != "" || view.LastError != "" {
		t.Fatalf("expected range-limit fallback to succeed cleanly, warning=%q lastError=%q", warning, view.LastError)
	}
	if _, total, err := m.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 10}); err != nil || total != 2 {
		t.Fatalf("expected 2 logs after range-limit fallback, total=%d err=%v", total, err)
	}
}

func TestSyncSiteHealsMissingModels(t *testing.T) {
	relay := newMockRelayServer(t)
	m := newTestManager(t)

	view, _, err := m.AddSite(context.Background(), SiteInput{
		BaseURL:  relay.srv.URL,
		Account:  "alice",
		Password: "secret123",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an existing site that has 0 models in DB.
	if err := m.store.ReplaceModels(context.Background(), view.ID, nil); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.store.HasSiteModels(context.Background(), view.ID); ok {
		t.Fatal("expected 0 models after clearing")
	}
	res, err := m.SyncSite(context.Background(), view.ID, SyncOptions{})
	if err != nil {
		t.Fatalf("SyncSite failed: %v", err)
	}
	if !res.OK || res.ModelsUpdated != 2 {
		t.Fatalf("expected SyncSite to heal missing models, got %+v", res)
	}
	if ok, _ := m.store.HasSiteModels(context.Background(), view.ID); !ok {
		t.Fatal("expected models populated after SyncSite")
	}
	_ = fmt.Sprintf("verified site %d", view.ID)
}
