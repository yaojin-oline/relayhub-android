package sqlite

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

const checkpointInterval = 6 * time.Hour
const defaultVacuumIdle = 5 * time.Minute

// maintenance is shared by transaction-scoped stores. TryLock makes background
// work yield to application operations without waiting for a write lock.
type maintenance struct {
	gate         sync.RWMutex
	lastActivity atomic.Int64
	cancel       context.CancelFunc
	done         chan struct{}
	closeOnce    sync.Once
	closeErr     error
	vacuum       bool
	idle         time.Duration
}

func (s *Store) checkpoint(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	var busy, frames, completed int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &completed); err != nil {
		return err
	}
	if busy != 0 {
		return fmt.Errorf("WAL checkpoint busy: frames=%d completed=%d", frames, completed)
	}
	return nil
}

func (s *Store) maintain(ctx context.Context, now time.Time, checkpoint bool) (bool, error) {
	state := s.maintenance
	if !state.gate.TryLock() {
		return false, nil
	}
	defer state.gate.Unlock()
	if checkpoint {
		if err := s.checkpoint(ctx); err != nil {
			return false, err
		}
	}
	if state.vacuum && now.Sub(time.Unix(0, state.lastActivity.Load())) >= state.idle {
		ctx, cancel := context.WithTimeout(ctx, s.timeout())
		defer cancel()
		var free int
		if err := s.db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
			return checkpoint, err
		}
		if free > 0 {
			if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
				return checkpoint, err
			}
		}
	}
	return checkpoint, nil
}

func (s *Store) startMaintenance(ctx context.Context, options Options) {
	idle := options.VacuumIdleAfter
	if idle <= 0 {
		idle = defaultVacuumIdle
	}
	// Open's context bounds startup. Once opened, Close owns maintenance lifetime.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	state := &maintenance{cancel: cancel, done: make(chan struct{}), vacuum: options.VacuumEnabled, idle: idle}
	state.lastActivity.Store(time.Now().UnixNano())
	s.maintenance = state
	go func() {
		defer close(state.done)
		ticks := time.NewTicker(time.Minute)
		defer ticks.Stop()
		lastCheckpoint := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticks.C:
				ran, err := s.maintain(ctx, now, now.Sub(lastCheckpoint) >= checkpointInterval)
				if ran {
					lastCheckpoint = now
				}
				if err != nil && ctx.Err() == nil {
					log.Printf("[store] SQLite maintenance: %v", err)
				}
			}
		}
	}()
}
