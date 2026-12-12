package telemetry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"relayhub/internal/model"
	"relayhub/internal/store"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Beat struct {
	InstallID        string          `json:"install_id"`
	FirstSeen        string          `json:"first_seen"`
	Version          string          `json:"version"`
	OS               string          `json:"os"`
	Arch             string          `json:"arch"`
	SiteTotal        int             `json:"site_total"`
	SiteOK           int             `json:"site_ok"`
	SiteErr          int             `json:"site_err"`
	Adapters         map[string]int  `json:"adapters"`
	Features         map[string]bool `json:"features"`
	DBBucket         string          `json:"db_bucket"`
	SyncOKBucket     string          `json:"sync_ok_bucket"`
	FirstSyncBucket  string          `json:"first_sync_bucket"`
	UptimeDaysBucket string          `json:"uptime_days_bucket"`
}
type Status struct {
	Enabled         bool   `json:"enabled"`
	InstallID       string `json:"install_id"`
	Endpoint        string `json:"endpoint"`
	LastBeatAt      string `json:"last_beat_at"`
	Version         string `json:"version"`
	UpdateAvailable bool   `json:"update_available"`
	UpdateRequired  bool   `json:"update_required"`
	LatestVersion   string `json:"latest_version"`
	UpdateURL       string `json:"update_url"`
}
type Reporter struct {
	Store                          store.Store
	DataDir, Endpoint, Version     string
	Logger                         *log.Logger
	mu                             sync.RWMutex
	enabled                        bool
	installID, firstSeen, lastBeat string
	config                         Config
	cancel                         context.CancelFunc
	rulesReloader                  func() error
	lastConfigAt                   time.Time
}

// New 创建上报器。version 由构建期注入（见 main.Version），留空时回落为 dev。
func New(st store.Store, dataDir string, settings model.Settings, logger *log.Logger, version string) *Reporter {
	endpoint := strings.TrimRight(settings.TelemetryEndpoint, "/")
	if endpoint == "" {
		endpoint = "https://telemetry.yaojin.online"
	}
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	r := &Reporter{Store: st, DataDir: dataDir, Endpoint: endpoint, Version: version, Logger: logger, enabled: settings.TelemetryEnabled}

	r.loadID()
	r.loadState()
	return r
}
func (r *Reporter) loadID() {
	p := filepath.Join(r.DataDir, "install_id")
	b, e := os.ReadFile(p)
	id := strings.TrimSpace(string(b))
	if e != nil || !validUUID(id) {
		id = uuid4()
		_ = os.WriteFile(p, []byte(id+"\n"), 0644)
	}
	r.installID = id
}
func (r *Reporter) loadState() {
	p := filepath.Join(r.DataDir, "telemetry.json")
	var s struct {
		FirstSeen string `json:"first_seen"`
		LastBeat  string `json:"last_beat_at"`
	}
	if b, e := os.ReadFile(p); e == nil {
		_ = json.Unmarshal(b, &s)
	}
	if _, e := time.Parse(time.RFC3339, s.FirstSeen); e != nil {
		s.FirstSeen = time.Now().UTC().Format(time.RFC3339)
		_ = r.saveState(s.FirstSeen, "")
	}
	r.firstSeen, r.lastBeat = s.FirstSeen, s.LastBeat
}
func (r *Reporter) saveState(first, last string) error {
	b, _ := json.Marshal(struct {
		FirstSeen string `json:"first_seen"`
		LastBeat  string `json:"last_beat_at"`
	}{first, last})
	return os.WriteFile(filepath.Join(r.DataDir, "telemetry.json"), b, 0644)
}
func uuid4() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return s[14] == '4' && (strings.ContainsRune("89abAB", rune(s[19])))
}
func (r *Reporter) SetEnabled(v bool) {
	r.mu.Lock()
	r.enabled = v
	if !v && r.cancel != nil {
		r.cancel()
	}
	r.mu.Unlock()
}
func (r *Reporter) SetEndpoint(endpoint string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		endpoint = "https://telemetry.example.workers.dev"
	}
	r.Endpoint = endpoint
}

func (r *Reporter) Enabled() bool { r.mu.RLock(); defer r.mu.RUnlock(); return r.enabled }

// SetRulesReloader 注册规则热重载回调：远端规则落盘后立刻让 Manager 重新加载。
func (r *Reporter) SetRulesReloader(fn func() error) {
	r.mu.Lock()
	r.rulesReloader = fn
	r.mu.Unlock()
}
func (r *Reporter) Start(ctx context.Context) {
	r.mu.Lock()
	if r.cancel != nil {
		r.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.mu.Unlock()
	go func() {
		_ = r.UpdateConfig(runCtx)
		beatTimer := time.NewTimer(2 * time.Minute)
		configTimer := time.NewTicker(6 * time.Hour)
		defer beatTimer.Stop()
		defer configTimer.Stop()
		for {
			select {
			case <-beatTimer.C:
				_ = r.BeatNow(runCtx)
				hours := 6
				r.mu.RLock()
				if r.config.TelemetryIntervalHours > 0 {
					hours = r.config.TelemetryIntervalHours
				}
				r.mu.RUnlock()
				beatTimer.Reset(time.Duration(hours) * time.Hour)
			case <-configTimer.C:
				_ = r.UpdateConfig(runCtx)
			case <-runCtx.Done():
				return
			}
		}
	}()
}
func (r *Reporter) Stop() {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.mu.Unlock()
}
func (r *Reporter) snapshot(ctx context.Context) (Beat, error) {
	r.mu.Lock()
	id, first := r.installID, r.firstSeen
	if first == "" {
		first = time.Now().UTC().Format(time.RFC3339)
		r.firstSeen = first
		_ = r.saveState(first, r.lastBeat)
	}
	r.mu.Unlock()
	settings, e := r.Store.GetSettings(ctx)
	if e != nil {
		return Beat{}, e
	}
	snap, e := Collect(ctx, r.Store, settings, int64(time.Since(mustTime(first))/(24*time.Hour)))
	if e != nil {
		return Beat{}, e
	}
	if info, statErr := os.Stat(filepath.Join(r.DataDir, "relayhub.db")); statErr == nil {
		snap.DBBucket = DBBucket(info.Size() / 1024)
	}
	return Beat{InstallID: id, FirstSeen: first, Version: r.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, SiteTotal: snap.SiteTotal, SiteOK: snap.SiteOK, SiteErr: snap.SiteErr, Adapters: snap.Adapters, Features: snap.Features, DBBucket: snap.DBBucket, SyncOKBucket: snap.SyncOKBucket, FirstSyncBucket: snap.FirstSyncBucket, UptimeDaysBucket: snap.UptimeDaysBucket}, nil
}
func mustTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t
}
func (r *Reporter) BeatNow(ctx context.Context) error {
	if !r.Enabled() {
		return nil
	}
	b, e := r.snapshot(ctx)
	if e != nil {
		return e
	}
	raw, _ := json.Marshal(b)
	r.mu.RLock()
	endpoint := r.Endpoint
	r.mu.RUnlock()
	var last error
	for i := 0; i < 3; i++ {
		if !r.Enabled() {
			return nil
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v1/beat", strings.NewReader(string(raw)))
		if e != nil {
			return e
		}
		req.Header.Set("Content-Type", "application/json")
		c := http.Client{Timeout: 5 * time.Second}
		resp, e := c.Do(req)
		if e == nil {
			resp.Body.Close()
			if resp.StatusCode == 204 {
				now := time.Now().UTC().Format(time.RFC3339)
				r.mu.Lock()
				r.lastBeat = now
				_ = r.saveState(r.firstSeen, now)
				r.mu.Unlock()
				return nil
			}
			e = errors.New(resp.Status)
		}
		last = e
		if i < 2 {
			select {
			case <-time.After(Backoff(i)):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	// Telemetry failures are intentionally silent and never affect the main flow.
	_ = last
	return last
}
func (r *Reporter) Status() Status {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return Status{Enabled: r.enabled, InstallID: r.installID, Endpoint: r.Endpoint, LastBeatAt: r.lastBeat,
		Version:         r.Version,
		UpdateAvailable: CompareVersion(r.Version, r.config.LatestVersion) < 0,
		UpdateRequired:  CompareVersion(r.Version, r.config.MinVersion) < 0,
		LatestVersion:   r.config.LatestVersion,
		UpdateURL:       r.config.UpdateURL}
}

// ConfigView 是给「关于 / 版本页」的只读视图：当前版本、远端最新版本、下载地址与公告。
type ConfigView struct {
	Version            string `json:"version"`
	LatestVersion      string `json:"latest_version"`
	MinVersion         string `json:"min_version"`
	UpdateURL          string `json:"update_url"`
	UpdateAvailable    bool   `json:"update_available"`
	UpdateRequired     bool   `json:"update_required"`
	Notice             any    `json:"notice"`
	DomainRulesVersion int    `json:"domain_rules_version"`
}

func (r *Reporter) ConfigView() ConfigView {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return ConfigView{
		Version:            r.Version,
		LatestVersion:      r.config.LatestVersion,
		MinVersion:         r.config.MinVersion,
		UpdateURL:          r.config.UpdateURL,
		UpdateAvailable:    CompareVersion(r.Version, r.config.LatestVersion) < 0,
		UpdateRequired:     CompareVersion(r.Version, r.config.MinVersion) < 0,
		Notice:             r.config.Notice,
		DomainRulesVersion: r.config.DomainRulesVersion,
	}
}
func (r *Reporter) UpdateConfig(ctx context.Context) error {
	c, e := FetchConfig(ctx, r.Endpoint)
	if e != nil {
		return e
	}
	r.mu.Lock()
	r.config = c
	r.lastConfigAt = time.Now()
	reload := r.rulesReloader
	r.mu.Unlock()
	if e := SaveMergedRules(r.DataDir, c.DomainRules); e != nil {
		return e
	}
	if reload != nil && len(c.DomainRules) > 0 {
		if e := reload(); e != nil {
			r.Logger.Printf("域名规则热重载失败: %v", e)
		}
	}
	return nil
}
func (r *Reporter) ResetID() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.installID = uuid4()
	// Clearing first_seen makes the next successful heartbeat establish a new lifecycle.
	r.firstSeen = ""
	r.lastBeat = ""
	if e := os.WriteFile(filepath.Join(r.DataDir, "install_id"), []byte(r.installID+"\n"), 0644); e != nil {
		return e
	}
	return r.saveState(r.firstSeen, "")
}
