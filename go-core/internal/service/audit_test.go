package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
	"relayhub/internal/adapters"
	"relayhub/internal/model"
)

func auditSQL(t *testing.T, m *Manager, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(m.dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestAnalysisRejectsIncompleteQueries(t *testing.T) {
	for _, tc := range []struct{ name, query, message string }{
		{"profile", "DROP TABLE daily_stats", ""},
		{"models", "DROP TABLE usage_records", "模型排行"},
		// The profile query does not select site_id; the site ranking does.
		{"site ranking", "ALTER TABLE daily_stats RENAME COLUMN site_id TO broken_site_id", "站点排行"},
		{"sites", "DROP TABLE sites", "站点列表"},
		{"snapshots", "DROP TABLE snapshots", "站点快照"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(t)
			auditSQL(t, m, tc.query)
			result, err := m.Analysis(context.Background())
			if err == nil || result != nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("incomplete analysis accepted: %+v %v", result, err)
			}
		})
	}
}

func TestRulesLoadAndReloadRejectInvalidFile(t *testing.T) {
	m := newTestManager(t)
	const valid = `{"example.com":{"enabled":true,"login_path":"/original"}}`
	if err := m.SaveRules([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.dataDir, "domain_rules.json")
	if err := os.WriteFile(path, []byte(`{"example.com":{"enabled":"yes"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.ReloadRules(); err == nil {
		t.Fatal("reload hid invalid rules")
	}
	if m.Rules().Match("example.com").LoginPath != "/original" {
		t.Fatal("failed reload discarded valid rules")
	}
	if manager, err := NewManager(context.Background(), m.store, m.keyring, m.dataDir); err == nil {
		manager.Close()
		t.Fatal("startup ignored invalid rules")
	}
	// A failed file replacement must not publish the new in-memory rules.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveRules([]byte(`{"example.com":{"enabled":true,"login_path":"/replacement"}}`)); err == nil {
		t.Fatal("saving over directory succeeded")
	}
	if m.Rules().Match("example.com").LoginPath != "/original" {
		t.Fatal("failed save changed active rules")
	}
}

func TestPerfCacheConcurrentCoverageUpdates(t *testing.T) {
	m := &Manager{}
	key := sitePerfCacheKey(1, 24)
	m.perfCache.bySite = map[string]*sitePerfEntry{key: {fetchedAt: time.Now(), queriedKeys: map[string]bool{}, models: map[string]adapters.PerfModelSummary{}, series: map[string][]adapters.PerfSuccessPoint{}}}
	re := regexp.MustCompile("^$")
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				// Missing catalog names take the coverage-update path without network IO.
				got := m.fetchSitePerfSummaryCached(context.Background(), model.Site{ID: 1}, 24, []string{"missing"}, map[string][]string{"other": {"other"}}, re)
				if got == nil {
					t.Error("cached entry disappeared")
					return
				}
				m.perfCache.mu.Lock()
				current := m.perfCache.bySite[key]
				current.fetchedAt = time.Now()
				current.queriedKeys = map[string]bool{}
				m.perfCache.mu.Unlock()
			}
		}()
	}
	wg.Wait()
}

func TestManagerCloseCancelsSchedulerAndWaitsForDerivedWork(t *testing.T) {
	m := newTestManager(t)
	m.StartScheduler(context.Background())
	started, release, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.startSchedulerTask(context.Background(), func() { close(started); <-release; close(exited) })
	<-started
	closed := make(chan struct{})
	go func() { m.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned before derived work exited")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler shutdown blocked")
	}
	select {
	case <-exited:
	default:
		t.Fatal("derived work still running")
	}
	m.StartScheduler(context.Background())
	m.startSchedulerTask(context.Background(), func() { t.Error("work started after Close") })
	m.Close()
}

func TestQQGatewaySettingsRebuildAndDisable(t *testing.T) {
	m := newTestManager(t)
	n := m.notifications
	started := make(chan model.Settings, 8)
	stopped := make(chan struct{}, 8)
	n.runGateway = func(ctx context.Context, s model.Settings) { started <- s; <-ctx.Done(); stopped <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); n.runQQ(ctx) }()
	defer func() { cancel(); <-done }()
	settings := m.Settings()
	settings.QQBotEnabled, settings.QQBotAppID, settings.QQBotSecret = true, "app", "secret"
	awaitStart := func(want model.Settings) {
		t.Helper()
		select {
		case got := <-started:
			if got.QQBotAppID != want.QQBotAppID || got.QQBotSecret != want.QQBotSecret || got.QQBotWSURL != want.QQBotWSURL {
				t.Fatalf("stale gateway settings: %+v", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("gateway not rebuilt")
		}
	}
	for i := 0; i < 4; i++ {
		switch i {
		case 1:
			settings.QQBotSecret = "rotated"
		case 2:
			settings.QQBotAppID = "new-app"
		case 3:
			settings.QQBotWSURL = "wss://gateway.example/ws"
		}
		if err := m.SaveSettings(context.Background(), settings); err != nil {
			t.Fatal(err)
		}
		awaitStart(settings)
		if i > 0 {
			select {
			case <-stopped:
			default:
				t.Fatal("old gateway still running after replacement")
			}
		}
	}
	settings.QQBotEnabled = false
	if err := m.SaveSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("disabled gateway still running")
	}
	settings.QQBotEnabled = true
	if err := m.SaveSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	awaitStart(settings)
}

func seedQQToken(t *testing.T, s model.Settings) {
	t.Helper()
	qqTokenMu.Lock()
	old := qqTokenCache
	qqTokenCache.app, qqTokenCache.token = s.QQBotAppID, "test-token"
	qqTokenCache.secretHash = sha256.Sum256([]byte(s.QQBotSecret))
	qqTokenCache.expires = time.Now().Add(time.Hour)
	qqTokenMu.Unlock()
	t.Cleanup(func() { qqTokenMu.Lock(); qqTokenCache = old; qqTokenMu.Unlock() })
}

func TestQQConnectCancellationDuringHandshakeAndHello(t *testing.T) {
	for _, helloStage := range []bool{false, true} {
		t.Run(map[bool]string{false: "handshake", true: "Hello"}[helloStage], func(t *testing.T) {
			reached := make(chan struct{})
			var handler http.Handler
			if helloStage {
				handler = websocket.Handler(func(conn *websocket.Conn) { close(reached); var value any; _ = websocket.JSON.Receive(conn, &value) })
			} else {
				handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(reached); <-r.Context().Done() })
			}
			server := httptest.NewServer(handler)
			defer server.Close()
			settings := model.DefaultSettings()
			settings.QQBotAppID, settings.QQBotSecret, settings.QQBotWSURL = "test-app", "test-secret", "ws"+strings.TrimPrefix(server.URL, "http")
			seedQQToken(t, settings)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- (&qqBotGateway{settings: settings}).connect(ctx) }()
			select {
			case <-reached:
			case <-time.After(2 * time.Second):
				t.Fatal("connection never reached test server")
			}
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("canceled connection succeeded")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("connection ignored cancellation")
			}
		})
	}
}

func TestQQConnectProtocolExitDrainsReceiver(t *testing.T) {
	server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
		if websocket.JSON.Send(conn, map[string]any{"op": 10, "d": map[string]int{"heartbeat_interval": 60000}}) != nil {
			return
		}
		var auth any
		if websocket.JSON.Receive(conn, &auth) != nil {
			return
		}
		// The receive worker may fill its event buffer as the parent handles op 9.
		for i := 0; i < 64; i++ {
			if websocket.JSON.Send(conn, map[string]any{"op": 9}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	settings := model.DefaultSettings()
	settings.QQBotAppID, settings.QQBotSecret, settings.QQBotWSURL = "test-app", "test-secret", "ws"+strings.TrimPrefix(server.URL, "http")
	seedQQToken(t, settings)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := (&qqBotGateway{settings: settings}).connect(ctx)
	if err == nil || !strings.Contains(err.Error(), "invalid session") {
		t.Fatalf("unexpected protocol exit: %v", err)
	}
}

type qqTokenTransport func(*http.Request) (*http.Response, error)

func (f qqTokenTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestQQTokenCacheInvalidatesOnSecretRotation(t *testing.T) {
	settings := model.DefaultSettings()
	settings.QQBotAppID, settings.QQBotSecret = "app", "old"
	seedQQToken(t, settings)
	settings.QQBotSecret = "new"
	calls := 0
	client := &http.Client{Transport: qqTokenTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["clientSecret"] != "new" {
			t.Fatal("old secret reused")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	// An empty token response must fail instead of using the old secret's token.
	if token, err := qqAccessToken(context.Background(), settings, client); err == nil || token != "" || calls != 1 {
		t.Fatalf("rotated secret used stale token: %q %v calls=%d", token, err, calls)
	}
}
