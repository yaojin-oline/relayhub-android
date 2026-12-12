package service

import (
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"sync"
	"time"

	"relayhub/internal/model"
)

type modelSquareFailure struct {
	consecutive int
	nextAttempt time.Time
}

// Each scheduler owns its retry state. Only one round accesses it at a time.
type modelSquareScheduler struct {
	now       func() time.Time
	interval  func() time.Duration
	jitter    func() time.Duration
	timeout   time.Duration
	listSites func(context.Context) ([]model.Site, error)
	refresh   func(context.Context, int64) (*SyncResult, error)
	setKV     func(context.Context, string, string) error
	failures  map[int64]modelSquareFailure
}

func (m *Manager) newModelSquareScheduler() *modelSquareScheduler {
	return &modelSquareScheduler{
		now: time.Now,
		interval: func() time.Duration {
			return time.Duration(m.Settings().ModelSquareInterval()) * time.Minute
		},
		jitter:    func() time.Duration { return time.Duration(200+rand.IntN(601)) * time.Millisecond },
		timeout:   60 * time.Second,
		listSites: m.store.ListSites,
		refresh:   m.refreshModelSquare,
		setKV:     m.store.SetKV,
		failures:  make(map[int64]modelSquareFailure),
	}
}

func (s *modelSquareScheduler) run(ctx context.Context, changed <-chan struct{}) {
	ticker := time.NewTicker(s.interval())
	defer ticker.Stop()
	s.loop(ctx, ticker.C, changed, ticker.Reset, s.refreshRound)
}

// The loop keeps receiving ticks while a round runs, dropping them immediately.
// Tests inject ticks, the clock and the round without waiting for real minutes.
func (s *modelSquareScheduler) loop(ctx context.Context, ticks <-chan time.Time, changed <-chan struct{}, reset func(time.Duration), round func(context.Context)) {
	done := make(chan struct{}, 1)
	running := false
	var lastStart time.Time
	start := func() {
		running = true
		lastStart = s.now()
		go func() {
			round(ctx)
			done <- struct{}{}
		}()
		// Align the ticker with lastStart so its first tick cannot precede
		// the due time by the cost of starting the round.
		reset(s.interval())
	}
	if ctx.Err() != nil {
		return
	}
	start()
	for {
		select {
		case <-ctx.Done():
			if running {
				<-done
			}
			return
		case <-done:
			running = false
		case <-changed:
			// Settings changes start a fresh interval; they do not enqueue a round.
			reset(s.interval())
		case <-ticks:
			if !running && s.now().Sub(lastStart) >= s.interval() {
				start()
			}
		}
	}
}

func (s *modelSquareScheduler) refreshRound(ctx context.Context) {
	started := s.now()
	sites, err := s.listSites(ctx)
	if err != nil {
		log.Printf("[scheduler] model-square: list sites: %v", err)
		return
	}
	type outcome struct {
		id        int64
		attempted bool
		err       error
	}
	results := make(chan outcome, len(sites))
	limit := make(chan struct{}, 4)
	var workers sync.WaitGroup
	active := make(map[int64]bool, len(sites))
	var skipped int
dispatch:
	for _, site := range sites {
		if site.Status == "disabled" {
			continue
		}
		active[site.ID] = true
		if s.now().Before(s.failures[site.ID].nextAttempt) {
			skipped++
			continue
		}
		select {
		case <-ctx.Done():
			break dispatch
		case limit <- struct{}{}:
		}
		// One dispatcher spaces launches across all workers, rather than giving
		// four workers independent delays which could all expire together.
		timer := time.NewTimer(s.jitter())
		select {
		case <-ctx.Done():
			timer.Stop()
			<-limit
			break dispatch
		case <-timer.C:
		}
		workers.Add(1)
		go func(id int64) {
			defer workers.Done()
			defer func() { <-limit }()
			siteCtx, cancel := context.WithTimeout(ctx, s.timeout)
			defer cancel()
			result, err := s.refresh(siteCtx, id)
			if err == nil && siteCtx.Err() != nil {
				err = siteCtx.Err()
			}
			if err == nil && result != nil && !result.OK {
				err = fmt.Errorf("刷新站点 %d 模型广场: %s", id, result.Message)
			}
			results <- outcome{id: id, attempted: result != nil || err != nil, err: err}
		}(site.ID)
	}
	workers.Wait()
	close(results)
	var ok, failed int
	for result := range results {
		if !result.attempted {
			skipped++
			continue
		}
		if result.err == nil {
			ok++
			delete(s.failures, result.id)
			continue
		}
		failed++
		failure := s.failures[result.id]
		failure.consecutive++
		if failure.consecutive >= 3 {
			backoff := 5 * time.Minute
			for n := 3; n < failure.consecutive && backoff < 30*time.Minute; n++ {
				backoff = min(2*backoff, 30*time.Minute)
			}
			failure.nextAttempt = s.now().Add(backoff)
		}
		s.failures[result.id] = failure
		log.Printf("[scheduler] model-square: site=%d failures=%d next_attempt=%s: %v", result.id, failure.consecutive, failure.nextAttempt.Format(time.RFC3339), result.err)
	}
	if ctx.Err() == nil {
		for id := range s.failures {
			if !active[id] {
				delete(s.failures, id)
			}
		}
		if err := s.setKV(ctx, "last_model_square_at", s.now().Format(time.RFC3339)); err != nil {
			log.Printf("[scheduler] model-square: save completion time: %v", err)
		}
	}
	log.Printf("[scheduler] model-square: sites=%d ok=%d failed=%d duration=%s skipped=%d", ok+failed, ok, failed, s.now().Sub(started), skipped)
}
