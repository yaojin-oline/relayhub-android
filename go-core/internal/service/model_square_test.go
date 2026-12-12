package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"relayhub/internal/model"
)

func testModelSquareScheduler() *modelSquareScheduler {
	return &modelSquareScheduler{
		now: time.Now, interval: func() time.Duration { return 10 * time.Second },
		jitter: func() time.Duration { return 0 }, timeout: time.Second,
		listSites: func(context.Context) ([]model.Site, error) { return []model.Site{{ID: 1}, {ID: 2}}, nil },
		refresh: func(_ context.Context, id int64) (*SyncResult, error) {
			return &SyncResult{SiteID: id, OK: true}, nil
		},
		setKV: func(context.Context, string, string) error { return nil }, failures: make(map[int64]modelSquareFailure),
	}
}

func TestModelSquareLoopImmediateDueAndSettingsChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testModelSquareScheduler()
		now := time.Now()
		s.now = func() time.Time { return now }
		interval := 10 * time.Second
		s.interval = func() time.Duration { return interval }
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ticks := make(chan time.Time)
		changed := make(chan struct{})
		var calls int
		var resetTo time.Duration
		go s.loop(ctx, ticks, changed, func(d time.Duration) { resetTo = d }, func(context.Context) { calls++ })
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("startup calls=%d", calls)
		}
		now = now.Add(9 * time.Second)
		ticks <- now
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("ran before due: %d", calls)
		}
		now = now.Add(time.Second)
		ticks <- now
		synctest.Wait()
		if calls != 2 {
			t.Fatalf("did not run at deadline: %d", calls)
		}
		interval = 2 * time.Second
		changed <- struct{}{}
		synctest.Wait()
		if resetTo != interval {
			t.Fatalf("ticker reset=%s", resetTo)
		}
		now = now.Add(interval)
		ticks <- now
		synctest.Wait()
		if calls != 3 {
			t.Fatalf("new interval ignored: %d", calls)
		}
		cancel()
		synctest.Wait()
	})
}

func TestModelSquareLoopDropsTicksDuringRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testModelSquareScheduler()
		now := time.Now()
		s.now = func() time.Time { return now }
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ticks := make(chan time.Time)
		release := make(chan struct{})
		var calls int
		go s.loop(ctx, ticks, nil, func(time.Duration) {}, func(context.Context) { calls++; <-release })
		synctest.Wait()
		for range 3 {
			now = now.Add(10 * time.Second)
			ticks <- now
			synctest.Wait()
		}
		if calls != 1 {
			t.Fatalf("overlapping rounds: %d", calls)
		}
		release <- struct{}{}
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("queued a missed tick: %d", calls)
		}
		ticks <- now
		synctest.Wait()
		if calls != 2 {
			t.Fatalf("next tick did not run: %d", calls)
		}
		release <- struct{}{}
		synctest.Wait()
		cancel()
		synctest.Wait()
	})
}

func TestModelSquareTickerRunsEachInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testModelSquareScheduler()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var completions int
		s.setKV = func(context.Context, string, string) error { completions++; return nil }
		go s.run(ctx, nil)
		synctest.Wait()
		for want := 1; want <= 3; want++ {
			if completions != want {
				t.Fatalf("rounds=%d want=%d", completions, want)
			}
			time.Sleep(s.interval())
			synctest.Wait()
		}
		cancel()
		synctest.Wait()
	})
}

func TestModelSquareConcurrencyJitterAndFailureIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testModelSquareScheduler()
		s.timeout = time.Minute
		s.jitter = func() time.Duration { return 200 * time.Millisecond }
		s.listSites = func(context.Context) ([]model.Site, error) {
			sites := make([]model.Site, 10)
			for i := range sites {
				sites[i] = model.Site{ID: int64(i + 1)}
			}
			sites[9].Status = "disabled"
			return sites, nil
		}
		var mu sync.Mutex
		var starts []time.Time
		var active, peak, calls int
		s.refresh = func(_ context.Context, id int64) (*SyncResult, error) {
			mu.Lock()
			active++
			peak = max(peak, active)
			calls++
			starts = append(starts, time.Now())
			mu.Unlock()
			time.Sleep(2 * time.Second)
			mu.Lock()
			active--
			mu.Unlock()
			if id == 1 {
				return nil, errors.New("upstream unavailable")
			}
			return &SyncResult{OK: true}, nil
		}
		var completion string
		s.setKV = func(_ context.Context, key, value string) error {
			if key != "last_model_square_at" {
				t.Errorf("unexpected KV key=%s", key)
			}
			completion = value
			return nil
		}
		s.refreshRound(context.Background())
		if peak != 4 || calls != 9 || len(s.failures) != 1 || s.failures[1].consecutive != 1 {
			t.Fatalf("peak=%d calls=%d failures=%+v", peak, calls, s.failures)
		}
		for i := 1; i < len(starts); i++ {
			if starts[i].Sub(starts[i-1]) < 200*time.Millisecond {
				t.Fatalf("launches clustered: %v", starts)
			}
		}
		if _, err := time.Parse(time.RFC3339, completion); err != nil {
			t.Fatalf("invalid completion=%q: %v", completion, err)
		}
	})
}

func TestModelSquareTimeoutDoesNotBlockOtherSites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testModelSquareScheduler()
		var ok atomic.Int32
		s.refresh = func(ctx context.Context, id int64) (*SyncResult, error) {
			if id == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			ok.Add(1)
			return &SyncResult{OK: true}, nil
		}
		s.refreshRound(context.Background())
		if ok.Load() != 1 || s.failures[1].consecutive != 1 || len(s.failures) != 1 {
			t.Fatalf("timeout isolation failed: ok=%d failures=%+v", ok.Load(), s.failures)
		}
	})
}

func TestModelSquareBackoffAndRecovery(t *testing.T) {
	s := testModelSquareScheduler()
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.listSites = func(context.Context) ([]model.Site, error) { return []model.Site{{ID: 1}}, nil }
	calls := 0
	healthy := false
	s.refresh = func(context.Context, int64) (*SyncResult, error) {
		calls++
		if healthy {
			return &SyncResult{OK: true}, nil
		}
		return nil, errors.New("upstream failed")
	}
	for range 2 {
		s.refreshRound(context.Background())
		if !s.failures[1].nextAttempt.IsZero() {
			t.Fatal("backoff started before three failures")
		}
	}
	for _, want := range []time.Duration{5, 10, 20, 30, 30} {
		s.refreshRound(context.Background())
		if got := s.failures[1].nextAttempt.Sub(now); got != want*time.Minute {
			t.Fatalf("backoff=%s want=%s", got, want*time.Minute)
		}
		before := calls
		now = s.failures[1].nextAttempt.Add(-time.Nanosecond)
		s.refreshRound(context.Background())
		if calls != before {
			t.Fatal("retried before backoff expired")
		}
		now = now.Add(time.Nanosecond)
	}
	healthy = true
	s.refreshRound(context.Background())
	if len(s.failures) != 0 {
		t.Fatalf("success did not reset failures: %+v", s.failures)
	}
}

func TestModelSquareUsesOnlyPublicPathAndPreservesAccountState(t *testing.T) {
	var fail atomic.Bool
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/api/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{"system_name":"public","quota_per_unit":500000}}`))
		case "/api/pricing":
			if fail.Load() {
				_, _ = w.Write([]byte(`{"success":false,"message":"pricing unavailable"}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"data":[{"model_name":"gpt-test","model_ratio":1}]}`))
			}
		case "/", "/favicon.ico", "/logo.png", "/logo.svg":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected authenticated/log/checkin request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	m := newTestManager(t)
	defer m.Close()
	site := &model.Site{BaseURL: upstream.URL, Adapter: "newapi", Status: "active", LastLogTS: 123,
		CheckinEnabled: true, CheckedInToday: true, LastCheckinDay: "2026-12-09", LastSyncAt: "original"}
	if _, err := m.store.CreateSite(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	if err := m.store.UpdateSite(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	// CreateSite initializes these fields itself; establish the state being protected.
	baseline, err := m.store.GetSite(context.Background(), site.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := m.newModelSquareScheduler()
	if s.interval() != 300*time.Second || s.timeout != 60*time.Second {
		t.Fatalf("wrong defaults: interval=%s timeout=%s", s.interval(), s.timeout)
	}
	for range 100 {
		if d := s.jitter(); d < 200*time.Millisecond || d > 800*time.Millisecond {
			t.Fatalf("jitter out of bounds: %s", d)
		}
	}
	s.jitter = func() time.Duration { return 0 }
	s.refreshRound(context.Background())
	saved, err := m.store.GetSite(context.Background(), site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "active" || saved.LastLogTS != baseline.LastLogTS || !saved.CheckedInToday || !saved.CheckinEnabled || saved.LastCheckinDay != baseline.LastCheckinDay || saved.LastSyncAt != baseline.LastSyncAt {
		t.Fatalf("account state changed: %+v", saved)
	}
	models, err := m.store.ListModels(context.Background())
	if err != nil || len(models) != 1 {
		t.Fatalf("public models not saved: %+v %v", models, err)
	}
	fail.Store(true)
	s.refreshRound(context.Background())
	saved, err = m.store.GetSite(context.Background(), site.ID)
	if err != nil || !strings.Contains(saved.LastError, "pricing unavailable") || s.failures[site.ID].consecutive != 1 {
		t.Fatalf("warning not recorded as failure: site=%+v failures=%+v err=%v", saved, s.failures, err)
	}
	before := requests.Load()
	lock := m.siteLock(site.ID)
	lock.Lock()
	s.refreshRound(context.Background())
	lock.Unlock()
	if requests.Load() != before || s.failures[site.ID].consecutive != 1 {
		t.Fatal("busy site was fetched or counted as a failure")
	}
	if value, ok := m.store.GetKV(context.Background(), "last_model_square_at"); !ok || value == "" {
		t.Fatal("missing completion KV")
	}
	fail.Store(false)
	s.refreshRound(context.Background())
	saved, err = m.store.GetSite(context.Background(), site.ID)
	if err != nil || saved.LastError != "" || len(s.failures) != 0 {
		t.Fatalf("recovery failed: site=%+v err=%v", saved, err)
	}
	fail.Store(true)
	result, err := m.SyncPublicInfo(context.Background(), site.ID)
	if err != nil || result == nil || !result.OK || !strings.Contains(result.Message, "pricing unavailable") {
		t.Fatalf("manual public sync warning contract changed: %+v %v", result, err)
	}
	lock.Lock()
	_, err = m.SyncPublicInfo(context.Background(), site.ID)
	lock.Unlock()
	if err == nil || !strings.Contains(err.Error(), "正在同步中") {
		t.Fatalf("manual public sync busy contract changed: %v", err)
	}
}
