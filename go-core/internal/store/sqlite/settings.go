package sqlite

import "context"

import (
	"database/sql"
	"encoding/json"
	"errors"
	"relayhub/internal/model"
	"strings"
)

func (s *Store) GetSettings(ctx context.Context) (model.Settings, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	settings := model.DefaultSettings()
	var raw string
	err := s.executor().QueryRowContext(ctx, `SELECT value FROM settings WHERE key='app_settings'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, s.SaveSettings(ctx, settings)
	}
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return settings, err
	}
	// Telemetry was added after existing settings records; absence means the
	// documented default (enabled), while an explicit false remains opt-out.
	if !strings.Contains(raw, `"telemetry_enabled"`) {
		settings.TelemetryEnabled = true
	}
	if settings.SyncConcurrency <= 0 {
		settings.SyncConcurrency = 4
	}
	if settings.RequestTimeout <= 0 {
		settings.RequestTimeout = 30
	}
	if settings.LogBackfillDays <= 0 {
		settings.LogBackfillDays = 30
	} else if settings.LogBackfillDays > 365 {
		settings.LogBackfillDays = 365
	}
	if settings.LogPageSize <= 0 {
		settings.LogPageSize = 100
	} else if settings.LogPageSize > 1000 {
		settings.LogPageSize = 1000
	}
	if settings.MaxPagesPerSync <= 0 {
		settings.MaxPagesPerSync = 5
	} else if settings.MaxPagesPerSync > 100 {
		settings.MaxPagesPerSync = 100
	}
	if settings.ProfileThreshold <= 0 {
		settings.ProfileThreshold = model.DefaultProfileThreshold
	}
	if settings.ProfileMinSamples <= 0 {
		settings.ProfileMinSamples = 3
	}
	if settings.CaptchaTimeout <= 0 {
		settings.CaptchaTimeout = 120
	}
	if settings.SyncIntervalMinutes <= 0 {
		settings.SyncIntervalMinutes = 5
	}
	settings.ModelSquareIntervalMinutes = settings.ModelSquareInterval()
	settings.NormalizeNotifications()
	return settings, nil
}

func (s *Store) SaveSettings(ctx context.Context, settings model.Settings) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	settings.NormalizeNotifications()
	settings.SMTPPassword = ""
	settings.QQBotSecret = ""
	b, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.executor().ExecContext(ctx,
		`INSERT INTO settings(key,value) VALUES('app_settings',?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(b))
	return err
}

func (s *Store) GetKV(ctx context.Context, key string) (string, bool) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	var value string
	err := s.executor().QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&value)
	if err != nil {
		return "", false
	}
	return value, true
}

func (s *Store) SetKV(ctx context.Context, key, value string) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	_, err := s.executor().ExecContext(ctx,
		`INSERT INTO settings(key,value) VALUES(?,?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
