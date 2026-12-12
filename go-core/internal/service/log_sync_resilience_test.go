package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"relayhub/internal/model"
)

type advancedLogItem struct {
	ID        int64  `json:"id"`
	CreatedAt int64  `json:"created_at"`
	ModelName string `json:"model_name"`
	Quota     int64  `json:"quota"`
	Prompt    int64  `json:"prompt_tokens"`
	Comp      int64  `json:"completion_tokens"`
	TokenName string `json:"token_name"`
	RequestID string `json:"request_id"`
}

type seenLogQuery struct {
	Page    int
	StartTS int64
	EndTS   int64
}

type mockPagedRelay struct {
	srv             *httptest.Server
	mu              sync.Mutex
	logs            []advancedLogItem
	maxRangeDays    int64
	rejectAllSince  bool
	syntheticIDs    bool
	fail429OnceAt   int
	overview429Once bool
	logCalls        atomic.Int32
	loginCalls      atomic.Int32
	overviewCalls   atomic.Int32
	seenLogSince    []int64
	seenLogQueries  []seenLogQuery
}

func newMockPagedRelay(t *testing.T, logs []advancedLogItem) *mockPagedRelay {
	t.Helper()
	m := &mockPagedRelay{
		logs:         append([]advancedLogItem(nil), logs...),
		syntheticIDs: true,
	}
	authed := func(r *http.Request) bool {
		if c, err := r.Cookie("session"); err == nil && c.Value == "sess-1" {
			return true
		}
		return r.Header.Get("Authorization") == "Bearer tok-1"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>Paged Relay</title></head></html>`))
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"system_name": "Paged Relay", "quota_per_unit": 500000,
				"checkin_enabled": false, "password_login_enabled": true,
			},
		})
	})
	mux.HandleFunc("/api/user/login", func(w http.ResponseWriter, r *http.Request) {
		m.loginCalls.Add(1)
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "sess-1", Path: "/"})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"access_token": "tok-1", "token_type": "Bearer",
				"user": map[string]any{"username": "u", "group": "default", "quota": 5000000, "used_quota": 0, "request_count": len(m.logs)},
			},
		})
	})
	mux.HandleFunc("/api/user/self", func(w http.ResponseWriter, r *http.Request) {
		m.overviewCalls.Add(1)
		m.mu.Lock()
		ov429 := m.overview429Once
		m.overview429Once = false
		m.mu.Unlock()
		if ov429 {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"username": "u", "group": "default", "quota": 5000000, "used_quota": 0, "request_count": len(m.logs)},
		})
	})
	mux.HandleFunc("/api/log/self/stat", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota": 0}})
	})
	mux.HandleFunc("/api/pricing", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
	})
	mux.HandleFunc("/api/log/self", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		callNum := int(m.logCalls.Add(1))
		p, _ := strconv.Atoi(r.URL.Query().Get("p"))
		if p < 1 {
			p = 1
		}
		ps, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
		if ps <= 0 || ps > 100 {
			ps = 100
		}
		startTS, _ := strconv.ParseInt(r.URL.Query().Get("start_timestamp"), 10, 64)
		endTS, _ := strconv.ParseInt(r.URL.Query().Get("end_timestamp"), 10, 64)

		m.mu.Lock()
		m.seenLogSince = append(m.seenLogSince, startTS)
		m.seenLogQueries = append(m.seenLogQueries, seenLogQuery{Page: p, StartTS: startTS, EndTS: endTS})
		if m.fail429OnceAt > 0 && callNum == m.fail429OnceAt {
			m.fail429OnceAt = 0
			m.mu.Unlock()
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if (m.rejectAllSince && startTS != 0) || (m.maxRangeDays > 0 && (startTS == 0 || endTS-startTS > m.maxRangeDays*86400)) {
			m.mu.Unlock()
			days := m.maxRangeDays
			if days <= 0 {
				days = 7
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"message": fmt.Sprintf("The time range cannot exceed %d days", days),
			})
			return
		}
		var filtered []advancedLogItem
		for _, item := range m.logs {
			if (startTS == 0 || item.CreatedAt >= startTS) && (endTS == 0 || item.CreatedAt <= endTS) {
				filtered = append(filtered, item)
			}
		}
		m.mu.Unlock()

		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].CreatedAt == filtered[j].CreatedAt {
				return filtered[i].ID > filtered[j].ID
			}
			return filtered[i].CreatedAt > filtered[j].CreatedAt
		})
		total := len(filtered)
		startIdx := (p - 1) * ps
		if startIdx > total {
			startIdx = total
		}
		endIdx := startIdx + ps
		if endIdx > total {
			endIdx = total
		}
		pageItems := make([]advancedLogItem, 0, endIdx-startIdx)
		for i, item := range filtered[startIdx:endIdx] {
			if m.syntheticIDs {
				item.ID = int64(startIdx + i + 1)
			}
			pageItems = append(pageItems, item)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"total": total,
				"items": pageItems,
			},
		})
	})

	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func TestFirstFullBackfillSlicedThenIncrementalWithSameSecondAndOutOfOrder(t *testing.T) {
	now := time.Now().Unix()
	var seed []advancedLogItem
	// Span 15 days (20..1 days ago) + 3 logs in the same second (now - 100).
	id := int64(1)
	for d := 15; d >= 1; d-- {
		seed = append(seed, advancedLogItem{
			ID: id, CreatedAt: now - int64(d)*86400 + 3600,
			ModelName: "gpt-4o", Quota: 50000, Prompt: 100, Comp: 50,
			TokenName: "k1", RequestID: fmt.Sprintf("hist-%d", id),
		})
		id++
	}
	sameSecTS := now - 2
	for k := 0; k < 3; k++ {
		seed = append(seed, advancedLogItem{
			ID: id, CreatedAt: sameSecTS,
			ModelName: "gpt-4o", Quota: 10000, Prompt: 10, Comp: 5,
			TokenName: "k1", RequestID: fmt.Sprintf("same-%d", k),
		})
		id++
	}

	relay := newMockPagedRelay(t, seed)
	relay.maxRangeDays = 7 // Server enforces max_range_days=7!
	mgr := newTestManager(t)
	defer mgr.Close()

	// Step 1: Initial AddSite should backfill ALL 18 logs across 7-day slices!
	view, warning, err := mgr.AddSite(context.Background(), SiteInput{
		BaseURL: relay.srv.URL, Account: "u", Password: "p",
	})
	if err != nil {
		t.Fatalf("AddSite failed: %v", err)
	}
	if warning != "" {
		t.Fatalf("unexpected warning: %q", warning)
	}
	_, total, err := mgr.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 100})
	if err != nil || total != 18 {
		t.Fatalf("expected all 18 sliced logs on initial backfill, got total=%d err=%v", total, err)
	}
	cur, err := mgr.store.GetLogCursor(context.Background(), view.ID)
	if err != nil || !cur.BackfillDone || cur.WatermarkTS == 0 || len(cur.PendingSlices) != 0 {
		t.Fatalf("unexpected cursor after full backfill: %+v err=%v", cur, err)
	}

	// Step 2: Add one same-second log at sameSecTS, one out-of-order late log 10s
	// before WatermarkTS (within adaptive boundary overlap), and one brand new log.
	relay.mu.Lock()
	relay.seenLogSince = nil
	relay.logs = append(relay.logs,
		advancedLogItem{ID: id, CreatedAt: sameSecTS, ModelName: "gpt-4o", Quota: 10000, Prompt: 10, Comp: 5, TokenName: "k1", RequestID: "same-late"},
		advancedLogItem{ID: id + 1, CreatedAt: cur.WatermarkTS - 10, ModelName: "gpt-4o", Quota: 20000, Prompt: 20, Comp: 10, TokenName: "k1", RequestID: "ooo-late"},
		advancedLogItem{ID: id + 2, CreatedAt: time.Now().Unix(), ModelName: "gpt-4o", Quota: 30000, Prompt: 30, Comp: 15, TokenName: "k1", RequestID: "fresh-new"},
	)
	relay.mu.Unlock()

	res, err := mgr.SyncSite(context.Background(), view.ID, SyncOptions{Manual: true})
	if err != nil {
		t.Fatalf("SyncSite failed: %v", err)
	}
	if res.LogsInserted != 3 {
		t.Fatalf("expected exactly 3 incremental logs inserted (with dedup of overlap), got %d", res.LogsInserted)
	}
	if res.PageBudget != mgr.Settings().MaxPagesPerSync {
		t.Fatalf("expected incremental PageBudget=%d, got %d", mgr.Settings().MaxPagesPerSync, res.PageBudget)
	}
	_, total2, err := mgr.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 100})
	if err != nil || total2 != 21 {
		t.Fatalf("expected 21 total unique logs, got %d err=%v", total2, err)
	}
	// Verify incremental sync queried with minimal adaptive overlap, NOT 600s or 30d!
	relay.mu.Lock()
	sinces := append([]int64(nil), relay.seenLogSince...)
	relay.mu.Unlock()
	if len(sinces) != 1 || sinces[0] < cur.WatermarkTS-60 || sinces[0] > cur.WatermarkTS {
		t.Fatalf("expected single incremental query with adaptive overlap in [%d, %d], got %v", cur.WatermarkTS-60, cur.WatermarkTS, sinces)
	}
	// Verify session reuse: no second login occurred!
	if relay.loginCalls.Load() != 1 {
		t.Fatalf("expected session reuse without re-login, loginCalls=%d", relay.loginCalls.Load())
	}
}

func TestCheckpointResumeAcrossPageBudgetAnd429Cooldown(t *testing.T) {
	now := time.Now().Unix()
	var seed []advancedLogItem
	// Create 110 logs spread across last 110 minutes (unique timestamps so narrowing works cleanly).
	for i := 0; i < 110; i++ {
		seed = append(seed, advancedLogItem{
			ID:        int64(i + 1),
			CreatedAt: now - int64(i*60) - 10,
			ModelName: "gpt-4o",
			Quota:     1000,
			Prompt:    10,
			Comp:      5,
			TokenName: "k1",
			RequestID: fmt.Sprintf("r-%d", i+1),
		})
	}
	relay := newMockPagedRelay(t, seed)
	mgr := newTestManager(t)
	defer mgr.Close()

	// First create site cleanly with small page size & budget=2, and inject 429 on 2nd log request.
	s := mgr.Settings()
	s.LogPageSize = 20
	s.MaxPagesPerSync = 2
	s.LogBackfillDays = 1
	if err := mgr.SaveSettings(context.Background(), s); err != nil {
		t.Fatal(err)
	}

	// Trigger 429 on the 2nd log call (after page 1 saved 20 newest logs!).
	relay.fail429OnceAt = 2
	view, _, err := mgr.AddSite(context.Background(), SiteInput{
		BaseURL: relay.srv.URL, Account: "u", Password: "p",
	})
	if err != nil {
		t.Fatalf("AddSite failed: %v", err)
	}

	// Page 1 (20 entries) must ALREADY be saved despite page 2 hitting 429,
	// AND WatermarkTS must stay 0 while CooldownUntil is set!
	_, count1, _ := mgr.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 200})
	if count1 != 20 {
		t.Fatalf("expected 20 partial entries persisted before 429, got %d", count1)
	}
	cur1, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
	if cur1.WatermarkTS != 0 || cur1.CooldownUntil <= time.Now().Unix() || len(cur1.PendingSlices) == 0 {
		t.Fatalf("expected paused cursor with cooldown and watermark=0, got %+v", cur1)
	}

	// Non-manual scheduled sync during cooldown must respect cooldown and not call upstream logs.
	callsBeforeCooldownCheck := relay.logCalls.Load()
	_, _ = mgr.SyncSite(context.Background(), view.ID, SyncOptions{Manual: false})
	if relay.logCalls.Load() != callsBeforeCooldownCheck {
		t.Fatalf("expected scheduled sync to respect 429 cooldown")
	}

	// Clear cooldown (simulating time passing) and reduce budget to 2 pages per incremental sync
	// by setting BackfillDone=false? Backfill budget uses max(MaxPages, 40), so the very next
	// sync should pull ALL remaining 90 logs in one clean resume pass!
	_, err = mgr.SyncSite(context.Background(), view.ID, SyncOptions{Manual: true})
	if err != nil {
		t.Fatalf("resume SyncSite failed: %v", err)
	}
	_, countFinal, _ := mgr.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 200})
	if countFinal != 110 {
		t.Fatalf("expected all 110 logs recovered after checkpoint resume, got %d", countFinal)
	}
	cur2, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
	if !cur2.BackfillDone || cur2.WatermarkTS == 0 || len(cur2.PendingSlices) != 0 || cur2.CooldownUntil != 0 {
		t.Fatalf("expected completed cursor state, got %+v", cur2)
	}
}

func TestReLoginDoesNotReBackfillAndOverview429DoesNotTriggerLogin(t *testing.T) {
	now := time.Now().Unix()
	seed := []advancedLogItem{
		{ID: 1, CreatedAt: now - 100, ModelName: "gpt-4o", Quota: 1000, RequestID: "r-1"},
	}
	relay := newMockPagedRelay(t, seed)
	mgr := newTestManager(t)
	defer mgr.Close()

	view, _, err := mgr.AddSite(context.Background(), SiteInput{
		BaseURL: relay.srv.URL, Account: "u", Password: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
	if !cur.BackfillDone || cur.WatermarkTS == 0 {
		t.Fatalf("expected initial backfill done, got %+v", cur)
	}

	// Simulate 429 on FetchOverview during SyncSite: must NOT trigger POST /api/user/login!
	loginsBefore := relay.loginCalls.Load()
	relay.mu.Lock()
	relay.overview429Once = true
	relay.mu.Unlock()
	if _, syncErr := mgr.SyncSite(context.Background(), view.ID, SyncOptions{Manual: true}); syncErr == nil {
		t.Fatal("expected error when FetchOverview returns 429")
	}
	if relay.loginCalls.Load() != loginsBefore {
		t.Fatalf("429 on FetchOverview must not burn login endpoint: before=%d after=%d", loginsBefore, relay.loginCalls.Load())
	}

	// Now trigger LoginAndPrime on already-backfilled site: log query must be incremental
	// AND obey tight MaxPagesPerSync (not 40-page backfill budget)!
	s := mgr.Settings()
	s.LogPageSize = 2
	s.MaxPagesPerSync = 2
	if err := mgr.SaveSettings(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	relay.mu.Lock()
	relay.seenLogSince = nil
	relay.seenLogQueries = nil
	for i := 0; i < 6; i++ {
		relay.logs = append(relay.logs, advancedLogItem{
			ID: int64(100 + i), CreatedAt: cur.WatermarkTS + int64(i+1),
			ModelName: "gpt-4o", Quota: 1000, RequestID: fmt.Sprintf("relogin-new-%d", i),
		})
	}
	relay.mu.Unlock()
	if err := mgr.LoginAndPrime(context.Background(), view.ID); err != nil {
		t.Fatalf("LoginAndPrime failed: %v", err)
	}
	relay.mu.Lock()
	sinces := append([]int64(nil), relay.seenLogSince...)
	queries := append([]seenLogQuery(nil), relay.seenLogQueries...)
	relay.mu.Unlock()
	if len(sinces) < 1 || sinces[0] < cur.WatermarkTS-60 || sinces[0] > cur.WatermarkTS {
		t.Fatalf("expected re-login on already-synced site to query incrementally with minimal overlap, got %v", sinces)
	}
	if len(queries) != 2 {
		t.Fatalf("expected LoginAndPrime on already-backfilled site to obey tight MaxPagesPerSync=2 (not 40), got %d log calls: %+v", len(queries), queries)
	}
}

func TestIncrementalSyncTightPageBudgetAndAdaptiveOverlap(t *testing.T) {
	// Verify adaptive overlap formula directly across sync intervals.
	s := model.DefaultSettings()
	s.SyncIntervalMinutes = 1
	if got := computeIncrementalOverlap(s, 60); got != 15 {
		t.Fatalf("1m interval overlap = %d, want 15", got)
	}
	s.SyncIntervalMinutes = 5
	if got := computeIncrementalOverlap(s, 300); got != 30 {
		t.Fatalf("5m interval overlap = %d, want 30", got)
	}
	s.SyncIntervalMinutes = 60
	if got := computeIncrementalOverlap(s, 3600); got != 60 {
		t.Fatalf("60m interval overlap = %d, want 60", got)
	}
	s.SyncIntervalMinutes = 5
	if got := computeIncrementalOverlap(s, 10); got != 15 {
		t.Fatalf("short elapsed overlap = %d, want 15", got)
	}

	now := time.Now().Unix()
	seed := []advancedLogItem{
		{ID: 1, CreatedAt: now - 3600, ModelName: "gpt-4o", Quota: 1000, RequestID: "seed-1"},
	}
	relay := newMockPagedRelay(t, seed)
	mgr := newTestManager(t)
	defer mgr.Close()

	s = mgr.Settings()
	s.LogBackfillDays = 1
	s.LogPageSize = 2
	s.MaxPagesPerSync = 2
	s.SyncIntervalMinutes = 5
	if err := mgr.SaveSettings(context.Background(), s); err != nil {
		t.Fatal(err)
	}

	view, _, err := mgr.AddSite(context.Background(), SiteInput{
		BaseURL: relay.srv.URL, Account: "u", Password: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
	if !cur.BackfillDone || cur.WatermarkTS == 0 {
		t.Fatalf("expected completed initial backfill, got %+v", cur)
	}

	// Move watermark back 120s (simulating an earlier sync) and add 7 new logs
	// in [WatermarkTS+10, WatermarkTS+70] (requires 4 pages at page_size=2).
	// Even if Backfill:true were mistakenly passed on an already-backfilled site,
	// incremental page budget must remain tightly capped at MaxPagesPerSync=2.
	cur.WatermarkTS -= 120
	cur.HeadTS = cur.WatermarkTS
	if err := mgr.store.SaveLogCursor(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	relay.mu.Lock()
	relay.seenLogQueries = nil
	for i := 0; i < 7; i++ {
		relay.logs = append(relay.logs, advancedLogItem{
			ID: int64(10 + i), CreatedAt: cur.WatermarkTS + int64((i+1)*10),
			ModelName: "gpt-4o", Quota: 1000, RequestID: fmt.Sprintf("inc-%d", i),
		})
	}
	relay.mu.Unlock()

	res, err := mgr.SyncSite(context.Background(), view.ID, SyncOptions{Backfill: true})
	if err != nil {
		t.Fatalf("SyncSite failed: %v", err)
	}
	if res.PageBudget != 2 || res.PagesFetched != 2 || res.LogRequests != 2 {
		t.Fatalf("expected tight page budget 2/2/2 on incremental round, got budget=%d pages=%d logReqs=%d", res.PageBudget, res.PagesFetched, res.LogRequests)
	}
	if res.SyncMode != "incremental" {
		t.Fatalf("expected SyncMode=incremental, got %q", res.SyncMode)
	}
	if res.PendingSlices != 1 {
		t.Fatalf("expected 1 checkpoint slice remaining after page budget=2, got %d", res.PendingSlices)
	}

	// Subsequent scheduled rounds drain the remaining checkpoint pages under tight budget=2
	// without ever widening PageBudget to 40.
	for step := 0; step < 3; step++ {
		curNow, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
		if len(curNow.PendingSlices) == 0 {
			break
		}
		resNext, err := mgr.SyncSite(context.Background(), view.ID, SyncOptions{})
		if err != nil {
			t.Fatalf("scheduled resume %d failed: %v", step, err)
		}
		if resNext.PageBudget != 2 {
			t.Fatalf("expected resume round budget=2, got %d", resNext.PageBudget)
		}
	}
	_, total, _ := mgr.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 50})
	if total != 8 {
		t.Fatalf("expected all 8 logs collected across tight 2-page rounds, got %d", total)
	}
}

func TestPendingBackfillNeverRebuilds30DaySlicesOrReRequestsNarrowedWindow(t *testing.T) {
	now := time.Now().Unix()
	var seed []advancedLogItem
	// Create 15 logs ending 305s ago (20s apart: now-305 .. now-585) plus 2 older logs
	// (10d and 16d ago) so we can simulate 5m passing after initial page-1 pause without
	// putting already-fetched logs inside the new 5m head window.
	id := int64(1)
	for i := 0; i < 15; i++ {
		seed = append(seed, advancedLogItem{
			ID: id, CreatedAt: now - 305 - int64(i*20),
			ModelName: "gpt-4o", Quota: 1000, RequestID: fmt.Sprintf("recent-%d", i),
		})
		id++
	}
	seed = append(seed,
		advancedLogItem{ID: id, CreatedAt: now - 10*86400, ModelName: "gpt-4o", Quota: 1000, RequestID: "old-10d"},
		advancedLogItem{ID: id + 1, CreatedAt: now - 16*86400, ModelName: "gpt-4o", Quota: 1000, RequestID: "old-16d"},
	)

	relay := newMockPagedRelay(t, seed)
	mgr := newTestManager(t)
	defer mgr.Close()

	s := mgr.Settings()
	s.LogBackfillDays = 20
	s.LogPageSize = 5
	s.MaxPagesPerSync = 2
	if err := mgr.SaveSettings(context.Background(), s); err != nil {
		t.Fatal(err)
	}

	// Trigger 429 right after page 1 (which fetches the newest 5 logs: [now-385, now-305]).
	// EndTS is narrowed to now-385 while WatermarkTS stays 0!
	relay.fail429OnceAt = 2
	view, _, err := mgr.AddSite(context.Background(), SiteInput{
		BaseURL: relay.srv.URL, Account: "u", Password: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	cur1, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
	if cur1.WatermarkTS != 0 || len(cur1.PendingSlices) == 0 || !cur1.PendingSlices[0].Partial {
		t.Fatalf("expected paused partial slice with WatermarkTS=0, got %+v", cur1)
	}

	// Simulate that initial AddSite happened at T0 = now - 300s (right after the
	// first 5 logs ending at now-305s) and narrowed EndTS fell within [HeadTS-600, HeadTS].
	// The old code (`EndTS >= HeadTS - 600`) would overwrite EndTS back to queryUntil!
	cur1.HeadTS = now - 300
	cur1.CooldownUntil = 0
	narrowedEndTS := cur1.PendingSlices[0].EndTS
	if narrowedEndTS >= cur1.HeadTS || narrowedEndTS < cur1.HeadTS-600 {
		t.Fatalf("test setup expected narrowedEndTS (%d) inside [HeadTS-600, HeadTS) where HeadTS=%d", narrowedEndTS, cur1.HeadTS)
	}
	if err := mgr.store.SaveLogCursor(context.Background(), cur1); err != nil {
		t.Fatal(err)
	}
	// Clear per-host 429 gate as well so the scheduled round can run immediately.
	g := mgr.hostGateFor(view.Domain)
	g.mu.Lock()
	g.cooldownUntil = time.Time{}
	g.mu.Unlock()

	relay.mu.Lock()
	relay.seenLogQueries = nil
	relay.mu.Unlock()

	// Scheduled round (Manual: false) with WatermarkTS == 0 must:
	// 1. Use tight MaxPagesPerSync=2 (NOT 40!)
	// 2. NOT rebuild 20/30-day slices
	// 3. NOT overwrite narrowedEndTS back to now+60 (must query narrowedEndTS, never re-querying > narrowedEndTS in that slice!)
	res, err := mgr.SyncSite(context.Background(), view.ID, SyncOptions{Manual: false})
	if err != nil {
		t.Fatalf("scheduled resume failed: %v", err)
	}
	if res.PageBudget != 2 || res.PagesFetched > 2 {
		t.Fatalf("expected scheduled resume while WatermarkTS==0 to obey tight budget=2, got budget=%d pages=%d", res.PageBudget, res.PagesFetched)
	}
	relay.mu.Lock()
	queries := append([]seenLogQuery(nil), relay.seenLogQueries...)
	relay.mu.Unlock()
	if len(queries) == 0 {
		t.Fatal("expected log queries during scheduled resume")
	}
	// First query may be the new head slice [narrowedEndTS, now+60]; the second query MUST resume at EndTS == narrowedEndTS (never > narrowedEndTS!).
	foundNarrowedResume := false
	for _, q := range queries {
		if q.EndTS == narrowedEndTS {
			foundNarrowedResume = true
		}
		if q.StartTS < now-21*86400 && q.EndTS > now-7*86400 {
			t.Fatalf("unexpected 20/30-day full slice rebuild query: %+v", q)
		}
	}
	if !foundNarrowedResume {
		t.Fatalf("expected narrowed slice to resume strictly at EndTS=%d without resetting to queryUntil, got queries=%+v", narrowedEndTS, queries)
	}
	// Also verify head slice did NOT re-query [cur1.HeadTS - 600, narrowedEndTS] (StartTS must be >= narrowedEndTS).
	if queries[0].StartTS < narrowedEndTS {
		t.Fatalf("head slice overlapped already-pending range below narrowedEndTS=%d: %+v", narrowedEndTS, queries[0])
	}

	// Drain remaining slices with scheduled syncs (2 pages each) until WatermarkTS is set.
	for step := 0; step < 10; step++ {
		cur, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
		if len(cur.PendingSlices) == 0 {
			break
		}
		_, err = mgr.SyncSite(context.Background(), view.ID, SyncOptions{Manual: false})
		if err != nil {
			t.Fatalf("drain step %d failed: %v", step, err)
		}
	}
	curDone, _ := mgr.store.GetLogCursor(context.Background(), view.ID)
	if !curDone.BackfillDone || curDone.WatermarkTS == 0 || len(curDone.PendingSlices) != 0 {
		t.Fatalf("expected backfill completed after draining slices, got %+v", curDone)
	}
	_, total, _ := mgr.Logs(context.Background(), model.LogFilter{SiteID: view.ID, Page: 1, Size: 50})
	if total != 17 {
		t.Fatalf("expected all 17 logs recovered without gaps, got %d", total)
	}
}

func TestForceZeroSinceResumeAndObservabilityLogs(t *testing.T) {
	now := time.Now().Unix()
	var seed []advancedLogItem
	for i := 0; i < 6; i++ {
		seed = append(seed, advancedLogItem{
			ID: int64(i + 1), CreatedAt: now - int64(i*10) - 5,
			ModelName: "gpt-4o", Quota: 1000, RequestID: fmt.Sprintf("fz-%d", i),
		})
	}
	// Older log from 2 days ago that must NOT be scanned during incremental ForceZeroSince!
	seed = append(seed, advancedLogItem{
		ID: 99, CreatedAt: now - 2*86400,
		ModelName: "gpt-4o", Quota: 1000, RequestID: "fz-old-2d",
	})

	relay := newMockPagedRelay(t, seed)
	relay.rejectAllSince = true
	mgr := newTestManager(t)
	defer mgr.Close()

	s := mgr.Settings()
	s.LogBackfillDays = 1
	s.LogPageSize = 2
	s.MaxPagesPerSync = 2
	if err := mgr.SaveSettings(context.Background(), s); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldOut)

	view, _, err := mgr.AddSite(context.Background(), SiteInput{
		BaseURL: relay.srv.URL, Account: "u", Password: "p",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Now add 1 brand new log and run incremental SyncSite on the rejectAllSince server.
	relay.mu.Lock()
	relay.seenLogQueries = nil
	relay.logs = append(relay.logs, advancedLogItem{
		ID: 200, CreatedAt: time.Now().Unix(),
		ModelName: "gpt-4o", Quota: 1000, RequestID: "fz-brand-new",
	})
	relay.mu.Unlock()

	res, err := mgr.SyncSite(context.Background(), view.ID, SyncOptions{})
	if err != nil {
		t.Fatalf("incremental SyncSite failed: %v", err)
	}
	if res.Requests <= 0 || res.LogRequests <= 0 || res.RangeStart <= 0 || res.RangeEnd <= res.RangeStart {
		t.Fatalf("expected populated observability fields on SyncResult, got %+v", res)
	}
	if res.LogsInserted != 1 {
		t.Fatalf("expected 1 new log inserted (and 2d-old log skipped by ForceZeroSince early-stop), got %d", res.LogsInserted)
	}
	logSchedulerSync("round sync", []SyncResult{*res})

	logged := logBuf.String()
	for _, needle := range []string{"[sync]", "mode=incremental", "reqs=", "fetched=", "range=", "[scheduler] round sync:"} {
		if !strings.Contains(logged, needle) {
			t.Fatalf("expected log output to contain %q, got:\n%s", needle, logged)
		}
	}
}
