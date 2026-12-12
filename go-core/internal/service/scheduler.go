package service

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"relayhub/internal/model"
)

type schedulerState struct {
	mu           sync.Mutex
	syncing      bool
	modelSyncing bool
	lastSync     time.Time
	lastModelDay string
	lastPruneDay string
}

func (m *Manager) StartScheduler(ctx context.Context) {
	m.schedulerLifecycle.Lock()
	defer m.schedulerLifecycle.Unlock()
	if m.closed || m.schedulerStarted || ctx.Err() != nil {
		return
	}
	m.schedulerStarted = true
	ctx, m.schedulerCancel = context.WithCancel(ctx)
	if m.notifications != nil {
		m.notifications.start(ctx)
	}
	lastModelDay, _ := m.store.GetKV(ctx, "last_model_sync_day")
	state := &schedulerState{lastPruneDay: model.LocalDay(time.Now()), lastModelDay: lastModelDay}
	m.pruneOldData(ctx)
	initialSyncDone := make(chan struct{})
	m.schedulerWG.Add(2)
	go func() {
		defer m.schedulerWG.Done()
		select {
		case <-ctx.Done():
			return
		case <-initialSyncDone:
		}
		m.newModelSquareScheduler().run(ctx, m.modelSquareSettingsChanged)
	}()
	go func() {
		defer m.schedulerWG.Done()
		select {
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
			return
		}
		// Run the initial sync synchronously so the startup model refresh does not
		// race with it for per-site locks.
		state.mu.Lock()
		state.syncing = true
		state.lastSync = time.Now()
		state.mu.Unlock()
		initial := m.SyncAll(ctx, SyncOptions{})
		state.mu.Lock()
		state.syncing = false
		state.lastSync = time.Now()
		state.mu.Unlock()
		logSchedulerSync("initial sync", initial)
		close(initialSyncDone)
		m.maybeSyncModels(ctx, state)

		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				settings := m.Settings()
				interval := time.Duration(settings.SyncIntervalMinutes) * time.Minute
				if interval <= 0 {
					interval = 5 * time.Minute
				}
				state.mu.Lock()
				due := time.Since(state.lastSync) >= interval
				state.mu.Unlock()
				if due {
					m.runScheduledSync(ctx, state)
				}
				m.maybeSyncModels(ctx, state)
				state.mu.Lock()
				pruneDue := state.lastPruneDay != model.LocalDay(time.Now())
				if pruneDue {
					state.lastPruneDay = model.LocalDay(time.Now())
				}
				state.mu.Unlock()
				if pruneDue {
					m.pruneOldData(ctx)
				}
			}
		}
	}()
}

func (m *Manager) pruneOldData(ctx context.Context) {
	cutoff := time.Now().AddDate(0, 0, -90).Format(time.RFC3339)
	_ = m.store.PruneSnapshots(ctx, cutoff)
	_ = m.store.PruneSyncRuns(ctx, cutoff)
}

func (m *Manager) runScheduledSync(ctx context.Context, state *schedulerState) {
	state.mu.Lock()
	if state.syncing {
		state.mu.Unlock()
		return
	}
	state.syncing = true
	state.lastSync = time.Now()
	state.mu.Unlock()
	m.startSchedulerTask(ctx, func() {
		defer func() {
			state.mu.Lock()
			state.syncing = false
			state.mu.Unlock()
		}()
		results := m.SyncAll(ctx, SyncOptions{})
		logSchedulerSync("round sync", results)
	})
}

func logSchedulerSync(phase string, results []SyncResult) {
	var failed int
	var totalReqs, totalLogReqs int64
	var totalFetched, totalInserted, totalPages int
	var minStart, maxEnd int64
	modes := map[string]int{}
	for _, r := range results {
		if !r.OK {
			failed++
		}
		totalReqs += r.Requests
		totalLogReqs += r.LogRequests
		totalFetched += r.LogsFetched
		totalInserted += r.LogsInserted
		totalPages += r.PagesFetched
		if r.RangeStart > 0 && (minStart == 0 || r.RangeStart < minStart) {
			minStart = r.RangeStart
		}
		if r.RangeEnd > maxEnd {
			maxEnd = r.RangeEnd
		}
		if r.SyncMode != "" {
			modes[r.SyncMode]++
		}
	}
	modeParts := make([]string, 0, len(modes))
	for k := range modes {
		modeParts = append(modeParts, k)
	}
	sort.Strings(modeParts)
	for i, k := range modeParts {
		modeParts[i] = fmt.Sprintf("%s:%d", k, modes[k])
	}
	modeSummary := strings.Join(modeParts, ",")
	if modeSummary == "" {
		modeSummary = "none"
	}
	log.Printf("[scheduler] %s: sites=%d failed=%d modes=[%s] reqs=%d(logs=%d) pages=%d fetched=%d inserted=%d range=%s",
		phase, len(results), failed, modeSummary, totalReqs, totalLogReqs, totalPages, totalFetched, totalInserted, formatLogRange(minStart, maxEnd))
}

func (m *Manager) maybeSyncModels(ctx context.Context, state *schedulerState) {
	settings := m.Settings()
	now := time.Now()
	today := model.LocalDay(now)
	if now.Hour() < settings.ModelSyncHour {
		return
	}
	state.mu.Lock()
	if state.syncing || state.modelSyncing || state.lastModelDay == today {
		state.mu.Unlock()
		return
	}
	sites, err := m.store.ListSites(ctx)
	if err != nil {
		state.mu.Unlock()
		return
	}
	hasActive := false
	for _, s := range sites {
		if s.Status != "disabled" {
			hasActive = true
			break
		}
	}
	if !hasActive {
		state.mu.Unlock()
		return
	}
	state.modelSyncing = true
	state.lastModelDay = today
	_ = m.store.SetKV(ctx, "last_model_sync_day", today)
	state.mu.Unlock()
	m.startSchedulerTask(ctx, func() {
		defer func() {
			state.mu.Lock()
			state.modelSyncing = false
			state.mu.Unlock()
		}()
		results := m.SyncAllModels(ctx)
		log.Printf("[scheduler] refreshed models for %d sites", len(results))
	})
}

// Serialize task registration against Close so Wait cannot race with Add.
func (m *Manager) startSchedulerTask(ctx context.Context, run func()) {
	m.schedulerLifecycle.Lock()
	defer m.schedulerLifecycle.Unlock()
	if m.closed || ctx.Err() != nil {
		return
	}
	m.schedulerWG.Add(1)
	go func() { defer m.schedulerWG.Done(); run() }()
}
