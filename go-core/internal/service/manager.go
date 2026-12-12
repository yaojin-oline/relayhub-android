package service

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"relayhub/internal/adapters"
	"relayhub/internal/model"
	"relayhub/internal/netx"
	"relayhub/internal/secure"
	"relayhub/internal/store"
)

type pooledClient struct {
	client      *netx.Client
	fingerprint string
	sessionSig  string
}

type hostGate struct {
	mu            sync.Mutex
	nextAt        time.Time
	cooldownUntil time.Time
}

type Manager struct {
	notifications *notificationService
	store         store.Store
	keyring       *secure.Keyring
	dataDir       string

	mu                         sync.RWMutex
	rulesMu                    sync.Mutex
	settingsMu                 sync.Mutex // Serializes persisted settings with their in-memory copy.
	settings                   model.Settings
	rules                      *adapters.RuleBook
	siteLocks                  map[int64]*sync.Mutex
	clients                    map[int64]*pooledClient
	hostGates                  map[string]*hostGate
	perfCache                  perfCache
	modelSquareSettingsChanged chan struct{}
	schedulerLifecycle         sync.Mutex
	schedulerWG                sync.WaitGroup
	schedulerCancel            context.CancelFunc
	schedulerStarted           bool
	closed                     bool
	closeOnce                  sync.Once
}

type SiteInput struct {
	BaseURL      string  `json:"base_url"`
	Account      string  `json:"account"`
	Password     string  `json:"password"`
	Remark       string  `json:"remark"`
	CurrencyRate float64 `json:"currency_rate"`
	Adapter      string  `json:"adapter"`
	Cookies      string  `json:"cookies"`
	AccessToken  string  `json:"access_token"`
	QuotaPerUnit float64 `json:"quota_per_unit"`
	// UseProxy is a pointer so partial updates (e.g. editing only the remark)
	// keep the stored value instead of silently disabling the proxy.
	UseProxy *bool `json:"use_proxy"`
}

type SiteView struct {
	model.Site
	Latest       *model.Snapshot `json:"latest"`
	BalanceCNY   float64         `json:"balance_cny"`
	TodayUsedCNY float64         `json:"today_used_cny"`
	WeekUsedCNY  float64         `json:"week_used_cny"`
	TotalUsedCNY float64         `json:"total_used_cny"`
	HasPassword  bool            `json:"has_password"`
	HasSession   bool            `json:"has_session"`
	DetectedType string          `json:"detected_type"`
}

type SyncResult struct {
	SiteID        int64  `json:"site_id"`
	OK            bool   `json:"ok"`
	Message       string `json:"message"`
	LogsInserted  int    `json:"logs_inserted"`
	LogsFetched   int    `json:"logs_fetched"`
	ModelsUpdated int    `json:"models_updated"`
	Requests      int64  `json:"requests"`
	LogRequests   int64  `json:"log_requests"`
	PagesFetched  int    `json:"pages_fetched"`
	PageBudget    int    `json:"page_budget"`
	RangeStart    int64  `json:"range_start"`
	RangeEnd      int64  `json:"range_end"`
	SyncMode      string `json:"sync_mode,omitempty"`
	PendingSlices int    `json:"pending_slices"`
	DurationMS    int64  `json:"duration_ms"`
}

type SyncOptions struct {
	Models        bool
	Backfill      bool
	ForceBackfill bool
	Manual        bool
	retriedAuth   bool
}

func NewManager(ctx context.Context, st store.Store, keyring *secure.Keyring, dataDir string) (*Manager, error) {
	settings, err := st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	if settings.CaptchaAPIKeyEnc != "" {
		if key, decErr := keyring.Decrypt(settings.CaptchaAPIKeyEnc); decErr == nil {
			settings.CaptchaAPIKey = key
		} else {
			log.Printf("验证码 API Key 解密失败，请在设置中重新填写: %v", decErr)
			settings.CaptchaAPIKeyEnc = ""
		}
	}
	if err := decryptNotificationSecrets(&settings, keyring); err != nil {
		return nil, err
	}
	settings.CaptchaAPIKeyConfigured = settings.CaptchaAPIKey != ""
	rebuildProxyPool(&settings)
	rules, err := loadRules(dataDir)
	if err != nil {
		return nil, err
	}
	m := New(st)
	m.keyring, m.dataDir, m.settings, m.rules = keyring, dataDir, settings, rules

	return m, nil
}

func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.schedulerLifecycle.Lock()
		m.closed = true
		if m.schedulerCancel != nil {
			m.schedulerCancel()
		}
		m.schedulerLifecycle.Unlock()
		m.schedulerWG.Wait()
		if m.notifications != nil {
			m.notifications.close()
		}
		m.evictAllClients()
	})
}

func loadRules(dataDir string) (*adapters.RuleBook, error) {
	path := dataDir + "/domain_rules.json"
	book, err := adapters.LoadRules(path)
	if err != nil {
		return nil, fmt.Errorf("域名规则加载失败: %w", err)
	}
	return book, nil
}

func (m *Manager) Settings() model.Settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	settings := m.settings
	settings.ProxyPool = append([]string(nil), settings.ProxyPool...)
	return settings
}

// rebuildProxyPool derives the usable proxy list from the global proxy, the
// manual node list and the (cached) subscription payload.
func rebuildProxyPool(settings *model.Settings) {
	pool, usable, _ := netx.BuildProxyPool(settings.Proxy, settings.ProxyNodes, settings.ProxySubContent)
	settings.ProxyPool = pool
	settings.ProxySubNodeCount = usable
}

// proxyPool returns the currently usable proxy URLs.
func (m *Manager) proxyPool() []string {
	settings := m.Settings()
	if len(settings.ProxyPool) > 0 {
		return settings.ProxyPool
	}
	pool, _, _ := netx.BuildProxyPool(settings.Proxy, settings.ProxyNodes, settings.ProxySubContent)
	return pool
}

// HasProxyPool reports whether at least one usable proxy is configured. The
// per-site switch stays disabled in the UI until this is true.
func (m *Manager) HasProxyPool() bool {
	return len(m.proxyPool()) > 0
}

// proxyForSite resolves the effective proxy of a site. An empty string means a
// direct connection, which is also the fallback when the proxy pool is empty so
// the site level switch can never point at nothing.
func (m *Manager) proxyForSite(site *model.Site) string {
	if site == nil || !site.UseProxy {
		return ""
	}
	return netx.PickProxy(m.proxyPool(), site.ID)
}

// RefreshProxyPool re-fetches the subscription (when configured), rebuilds the
// usable proxy pool and persists the result. It returns how many nodes are
// usable directly and how many need an external proxy core.
func (m *Manager) RefreshProxyPool(ctx context.Context) (int, int, error) {
	settings := m.Settings()
	subURL := settings.ProxySubscription
	subErr := ""
	if strings.TrimSpace(settings.ProxySubscription) != "" {
		timeout := time.Duration(settings.RequestTimeout) * time.Second
		if timeout < 15*time.Second {
			timeout = 20 * time.Second
		}
		content, err := netx.FetchSubscription(ctx, settings.ProxySubscription, timeout)
		if err != nil {
			subErr = err.Error()
		} else {
			settings.ProxySubContent = content
			settings.ProxySubFetchedAt = time.Now().Format(time.RFC3339)
		}
	}
	// The download may take seconds. Merge its result into the latest settings
	// so a concurrent save cannot be reverted by an old snapshot.
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	latest := m.Settings()
	if latest.ProxySubscription != subURL {
		return 0, 0, errors.New("代理订阅已更改，请重新刷新")
	}
	latest.ProxySubContent = settings.ProxySubContent
	latest.ProxySubFetchedAt = settings.ProxySubFetchedAt
	settings = latest
	rebuildProxyPool(&settings)
	settings.ProxySubError = subErr
	if err := m.store.SaveSettings(ctx, settings); err != nil {
		return settings.ProxySubNodeCount, 0, err
	}
	m.mu.Lock()
	m.settings = settings
	m.mu.Unlock()
	if m.notifications != nil {
		m.notifications.settingsChanged()
	}
	m.evictAllClients()
	entries := netx.ParseProxyList(settings.Proxy, settings.ProxyNodes, settings.ProxySubContent)
	unsupported := 0
	for _, entry := range entries {
		if !entry.Usable {
			unsupported++
		}
	}
	if subErr != "" {
		return settings.ProxySubNodeCount, unsupported, errors.New(subErr)
	}
	return settings.ProxySubNodeCount, unsupported, nil
}

// ProxyEntries exposes the parsed nodes (including unsupported ones) for the
// settings screen.
func (m *Manager) ProxyEntries() []netx.ProxyEntry {
	settings := m.Settings()
	return netx.ParseProxyList(settings.Proxy, settings.ProxyNodes, settings.ProxySubContent)
}

func (m *Manager) ReloadSettings(ctx context.Context) error {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	settings, err := m.store.GetSettings(ctx)
	if err != nil {
		return err
	}
	if settings.CaptchaAPIKeyEnc != "" {
		settings.CaptchaAPIKey, err = m.keyring.Decrypt(settings.CaptchaAPIKeyEnc)
		if err != nil {
			return fmt.Errorf("验证码 API Key 解密失败: %w", err)
		}
	}
	if err := decryptNotificationSecrets(&settings, m.keyring); err != nil {
		return err
	}
	settings.CaptchaAPIKeyConfigured = settings.CaptchaAPIKey != ""
	rebuildProxyPool(&settings)
	m.mu.Lock()
	m.settings = settings
	m.mu.Unlock()
	if m.notifications != nil {
		m.notifications.settingsChanged()
	}
	m.evictAllClients()
	return nil
}

func (m *Manager) SaveSettings(ctx context.Context, settings model.Settings) error {
	return m.SaveSettingsWithSecret(ctx, settings, "", false)
}

// SaveSettingsWithSecret updates settings while treating the CAPTCHA API key as
// a write-only secret. An empty newKey preserves the stored key; clear removes
// it. The plaintext key is never serialized into SQLite.
func (m *Manager) SaveSettingsWithSecret(ctx context.Context, settings model.Settings, newKey string, clear bool) error {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	current := m.Settings()
	settings.NormalizeNotifications()
	if err := m.prepareNotificationSecrets(&settings, current); err != nil {
		return err
	}
	settings.ModelSquareIntervalMinutes = settings.ModelSquareInterval()
	// Subscription cache is server-owned and omitted from public settings.
	if settings.ProxySubscription == current.ProxySubscription {
		settings.ProxySubContent = current.ProxySubContent
		settings.ProxySubFetchedAt = current.ProxySubFetchedAt
		settings.ProxySubError = current.ProxySubError
	} else {
		settings.ProxySubContent = ""
		settings.ProxySubFetchedAt = ""
		settings.ProxySubError = ""
	}
	settings.CaptchaAPIKeyEnc = current.CaptchaAPIKeyEnc
	settings.CaptchaAPIKey = current.CaptchaAPIKey
	if clear {
		settings.CaptchaAPIKeyEnc = ""
		settings.CaptchaAPIKey = ""
	}
	if newKey != "" {
		enc, err := m.keyring.Encrypt(newKey)
		if err != nil {
			return err
		}
		settings.CaptchaAPIKeyEnc = enc
		settings.CaptchaAPIKey = newKey
	}
	settings.CaptchaAPIKeyConfigured = settings.CaptchaAPIKey != ""
	rebuildProxyPool(&settings)
	if err := m.store.SaveSettings(ctx, settings); err != nil {
		return err
	}
	m.mu.Lock()
	m.settings = settings
	m.mu.Unlock()
	if m.notifications != nil {
		m.notifications.settingsChanged()
	}
	m.evictAllClients()
	if settings.ModelSquareIntervalMinutes != current.ModelSquareIntervalMinutes {
		select {
		case m.modelSquareSettingsChanged <- struct{}{}:
		default:
		}
	}
	return nil
}

func (m *Manager) ReloadRules() error {
	m.rulesMu.Lock()
	defer m.rulesMu.Unlock()
	book, err := loadRules(m.dataDir)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.rules = book
	m.mu.Unlock()
	return nil
}

// SaveRules publishes only a fully validated, durably written rule book.
func (m *Manager) SaveRules(data []byte) error {
	book, err := adapters.ParseRules(data)
	if err != nil {
		return err
	}
	m.rulesMu.Lock()
	defer m.rulesMu.Unlock()
	file, err := os.CreateTemp(m.dataDir, ".domain_rules-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(0o644); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(m.dataDir, "domain_rules.json")); err != nil {
		return err
	}
	m.mu.Lock()
	m.rules = book
	m.mu.Unlock()
	return nil
}

func (m *Manager) Rules() *adapters.RuleBook {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.rules
}

func (m *Manager) siteLock(id int64) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.siteLocks[id]
	if !ok {
		lock = &sync.Mutex{}
		m.siteLocks[id] = lock
	}
	return lock
}

func (m *Manager) ListSiteViews(ctx context.Context) ([]SiteView, error) {
	sites, err := m.store.ListSites(ctx)
	if err != nil {
		return nil, err
	}
	latest, err := m.store.LatestSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SiteView, 0, len(sites))
	for _, site := range sites {
		view := SiteView{
			Site:         site,
			HasPassword:  len(site.PasswordEnc) > 0,
			HasSession:   len(site.SessionEnc) > 0,
			DetectedType: site.Adapter,
		}
		view.Site.Avatar = AvatarURL(site.ID, site.Avatar)
		if snap, ok := latest[site.ID]; ok {
			s := snap
			view.Latest = &s
			view.BalanceCNY = snap.BalanceCNY
			view.TodayUsedCNY = snap.TodayUsedCNY
			view.WeekUsedCNY = snap.WeekUsedCNY
			view.TotalUsedCNY = snap.TotalUsedCNY
		}
		out = append(out, view)
	}
	return out, nil
}

func (m *Manager) GetSiteView(ctx context.Context, id int64) (*SiteView, error) {
	site, err := m.store.GetSite(ctx, id)
	if err != nil {
		return nil, err
	}
	if site == nil {
		return nil, errors.New("站点不存在")
	}
	latest, err := m.store.LatestSnapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	view := &SiteView{Site: *site, HasPassword: len(site.PasswordEnc) > 0, HasSession: len(site.SessionEnc) > 0, DetectedType: site.Adapter}
	view.Site.Avatar = AvatarURL(site.ID, site.Avatar)
	if latest != nil {
		view.Latest = latest
		view.BalanceCNY = latest.BalanceCNY
		view.TodayUsedCNY = latest.TodayUsedCNY
		view.WeekUsedCNY = latest.WeekUsedCNY
		view.TotalUsedCNY = latest.TotalUsedCNY
	}
	return view, nil
}

func (m *Manager) LoginPrimeBudget() time.Duration {
	settings := m.Settings()
	timeout := time.Duration(settings.CaptchaTimeout+90) * time.Second
	if timeout < 180*time.Second {
		timeout = 180 * time.Second
	}
	if settings.RequestTimeout > 60 {
		timeout += time.Duration(settings.RequestTimeout) * time.Second
	}
	return timeout
}

func (m *Manager) encodeSessionFromInput(baseURL, cookies, accessToken string) ([]byte, bool) {
	if strings.TrimSpace(cookies) == "" && strings.TrimSpace(accessToken) == "" {
		return nil, false
	}
	client, err := netx.New(baseURL, m.Settings(), netx.PickProxy(m.proxyPool(), 0))
	if err != nil {
		return nil, false
	}
	defer client.Close()
	client.ImportCookieString(cookies)
	if strings.TrimSpace(accessToken) != "" {
		client.SetBearer(accessToken, "Bearer")
	}
	session, err := client.ExportSession()
	if err != nil || session == "" {
		return nil, false
	}
	enc, err := m.keyring.EncryptBytes([]byte(session))
	if err != nil || len(enc) == 0 {
		return nil, false
	}
	return enc, true
}

func (m *Manager) AddSite(ctx context.Context, input SiteInput) (*SiteView, string, error) {
	base, err := netx.NormalizeBase(input.BaseURL)
	if err != nil {
		return nil, "", err
	}
	account := strings.TrimSpace(input.Account)
	if account == "" {
		// Anonymous probe mode: no credentials are required. The site is kept
		// for the public information it exposes (name, avatar, model plaza).
		account = store.DomainOf(base)
	}
	rate := input.CurrencyRate
	if rate <= 0 {
		rate = 1
	}
	adapterName := strings.TrimSpace(input.Adapter)
	if adapterName == "" {
		adapterName = "auto"
	}
	pwdEnc, err := m.keyring.EncryptBytes([]byte(input.Password))
	if err != nil {
		return nil, "", err
	}
	useProxy := false
	if input.UseProxy != nil {
		useProxy = *input.UseProxy
	}
	site := &model.Site{
		BaseURL:      base,
		Domain:       store.DomainOf(base),
		Adapter:      adapterName,
		Account:      account,
		PasswordEnc:  pwdEnc,
		CurrencyRate: rate,
		QuotaPerUnit: input.QuotaPerUnit,
		UseProxy:     useProxy && len(m.proxyPool()) > 0,
		Remark:       strings.TrimSpace(input.Remark),
		Status:       "active",
		MetaJSON:     "{}",
	}
	if site.QuotaPerUnit <= 0 {
		site.QuotaPerUnit = model.DefaultQuotaPerUnit
	}
	if _, err := m.store.CreateSite(ctx, site); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, "", errors.New("该站点地址和账号已存在")
		}
		return nil, "", err
	}
	warning := ""
	hasImportedSession := false
	if enc, ok := m.encodeSessionFromInput(site.BaseURL, input.Cookies, input.AccessToken); ok {
		_ = m.store.SaveSession(ctx, site.ID, enc, "Bearer")
		site.SessionEnc = enc
		hasImportedSession = true
	}
	loginCtx, cancel := context.WithTimeout(ctx, m.LoginPrimeBudget())
	defer cancel()
	hasCredentials := strings.TrimSpace(input.Password) != "" || hasImportedSession
	if !hasCredentials {
		// No password and no imported session: still pull the public
		// information (branding + model plaza) instead of refusing the site.
		if _, err := m.SyncPublicInfo(loginCtx, site.ID); err != nil {
			warning = err.Error()
			_ = m.store.UpdateSiteSyncState(ctx, site.ID, "anonymous", err.Error(), false, false, "")
		}
		view, _ := m.GetSiteView(ctx, site.ID)
		return view, warning, nil
	}
	if err := m.loginAndPrimeWithOptions(loginCtx, site.ID, loginPrimeOptions{PreferSession: hasImportedSession}); err != nil {
		warning = err.Error()
		// The login failed but the site is still reachable: keep whatever public
		// information can be collected so the entry is not a dead row.
		_, _ = m.SyncPublicInfo(loginCtx, site.ID)
		_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", err.Error(), false, false, "")
	}
	view, _ := m.GetSiteView(ctx, site.ID)
	return view, warning, nil
}

type BulkSiteResult struct {
	Index   int       `json:"index"`
	SiteID  int64     `json:"site_id,omitempty"`
	BaseURL string    `json:"base_url"`
	Account string    `json:"account"`
	OK      bool      `json:"ok"`
	Warning string    `json:"warning,omitempty"`
	Error   string    `json:"error,omitempty"`
	Site    *SiteView `json:"site,omitempty"`
}

// AddSites imports several sites with bounded concurrency. Each site still
// performs its own login + prime flow, so the caller should allow a generous
// HTTP timeout. Results are returned in input order.
func (m *Manager) AddSites(ctx context.Context, inputs []SiteInput, concurrency int) []BulkSiteResult {
	if concurrency <= 0 {
		concurrency = 3
	}
	if concurrency > 8 {
		concurrency = 8
	}
	results := make([]BulkSiteResult, len(inputs))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, input := range inputs {
		wg.Add(1)
		go func(i int, input SiteInput) {
			defer wg.Done()
			results[i] = BulkSiteResult{Index: i, BaseURL: input.BaseURL, Account: input.Account}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i].Error = ctx.Err().Error()
				return
			}
			if err := ctx.Err(); err != nil {
				results[i].Error = err.Error()
				return
			}
			view, warning, err := m.AddSite(ctx, input)
			if err != nil {
				results[i].Error = err.Error()
				return
			}
			results[i].OK = true
			results[i].Warning = warning
			results[i].Site = view
			if view != nil {
				results[i].SiteID = view.ID
			}
		}(i, input)
	}
	wg.Wait()
	return results
}

func (m *Manager) UpdateSite(ctx context.Context, id int64, input SiteInput) (*SiteView, error) {
	lock := m.siteLock(id)
	if !lock.TryLock() {
		return nil, errors.New("该站点正在同步中")
	}
	defer lock.Unlock()
	site, err := m.store.GetSite(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("读取站点 %d: %w", id, err)
	}
	if site == nil {
		return nil, errors.New("站点不存在")
	}
	oldBaseURL := site.BaseURL
	oldAccount := site.Account
	oldAdapter := site.Adapter
	oldRate := site.CurrencyRate
	oldQuotaPerUnit := site.QuotaPerUnit
	wasNeverSynced := site.LastSyncAt == ""
	wasError := site.Status == "error"
	hadNoSession := len(site.SessionEnc) == 0

	// Never persist the legacy plaintext token column.
	site.AccessToken = nil
	baseChanged := false
	if strings.TrimSpace(input.BaseURL) != "" {
		base, err := netx.NormalizeBase(input.BaseURL)
		if err != nil {
			return nil, err
		}
		if base != oldBaseURL {
			baseChanged = true
			site.BaseURL = base
			site.Domain = store.DomainOf(base)
			site.SessionEnc = nil
			site.AccessToken = nil
			site.LastLogTS = 0
		}
	}
	accountChanged := false
	if strings.TrimSpace(input.Account) != "" && strings.TrimSpace(input.Account) != oldAccount {
		accountChanged = true
		site.Account = strings.TrimSpace(input.Account)
		site.SessionEnc = nil
		site.AccessToken = nil
		site.LastLogTS = 0
	}
	passwordChanged := input.Password != ""
	if passwordChanged {
		enc, err := m.keyring.EncryptBytes([]byte(input.Password))
		if err != nil {
			return nil, err
		}
		site.PasswordEnc = enc
	}
	rateChanged := input.CurrencyRate > 0 && input.CurrencyRate != oldRate
	if input.CurrencyRate > 0 {
		site.CurrencyRate = input.CurrencyRate
	}
	quotaChanged := input.QuotaPerUnit > 0 && input.QuotaPerUnit != oldQuotaPerUnit
	if input.QuotaPerUnit > 0 {
		site.QuotaPerUnit = input.QuotaPerUnit
	}
	trimmedAdapter := strings.TrimSpace(input.Adapter)
	adapterChanged := trimmedAdapter != "" && trimmedAdapter != oldAdapter
	if trimmedAdapter != "" {
		site.Adapter = trimmedAdapter
	}
	proxySwitchChanged := false
	if input.UseProxy != nil {
		proxySwitchChanged = *input.UseProxy != site.UseProxy
		// Without a usable proxy pool the per-site switch can never be enabled.
		site.UseProxy = *input.UseProxy && m.HasProxyPool()
	}
	site.Remark = strings.TrimSpace(input.Remark)
	sessionImported := false
	if enc, ok := m.encodeSessionFromInput(site.BaseURL, input.Cookies, input.AccessToken); ok {
		site.SessionEnc = enc
		site.TokenType = "Bearer"
		sessionImported = true
	}
	if err := m.store.UpdateSite(ctx, site); err != nil {
		return nil, err
	}
	if baseChanged || accountChanged {
		_ = m.store.ResetLogCursor(ctx, site.ID)
	}
	if baseChanged || accountChanged || passwordChanged || sessionImported || adapterChanged || proxySwitchChanged {
		m.evictClient(site.ID)
	}
	configTouched := strings.TrimSpace(input.BaseURL) != "" || strings.TrimSpace(input.Account) != "" ||
		passwordChanged || sessionImported || trimmedAdapter != "" || input.CurrencyRate > 0 ||
		input.QuotaPerUnit > 0 || proxySwitchChanged
	if configTouched && site.Status != "disabled" {
		needLoginAndPrime := baseChanged || accountChanged || passwordChanged || sessionImported ||
			adapterChanged || hadNoSession || wasNeverSynced || wasError
		syncCtx, cancel := context.WithTimeout(ctx, m.LoginPrimeBudget())
		defer cancel()
		if needLoginAndPrime {
			if err := m.loginAndPrimeLocked(syncCtx, site.ID, loginPrimeOptions{
				PreferSession: sessionImported && !passwordChanged,
			}); err != nil {
				_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", err.Error(), false, false, "")
			}
		} else {
			hasModels, hasErr := m.store.HasSiteModels(ctx, site.ID)
			if rateChanged || quotaChanged || (hasErr == nil && !hasModels) {
				_, _ = m.syncSiteLocked(syncCtx, site.ID, SyncOptions{Models: true})
			}
		}
	}
	return m.GetSiteView(ctx, id)
}

func (m *Manager) DeleteSite(ctx context.Context, id int64) error {
	lock := m.siteLock(id)
	if !lock.TryLock() {
		return errors.New("该站点正在同步中")
	}
	defer lock.Unlock()
	m.evictClient(id)
	return m.store.DeleteSite(ctx, id)
}

func (m *Manager) detectAdapter(ctx context.Context, client *netx.Client) string {
	if resp, err := client.GetJSON(ctx, "/api/status"); err == nil {
		root, _ := resp.(map[string]any)
		data, _ := root["data"].(map[string]any)
		if data != nil {
			for _, key := range []string{"system_name", "version", "quota_per_unit", "password_login_enabled"} {
				if _, ok := data[key]; ok {
					return "newapi"
				}
			}
		}
		if _, ok := root["version"]; ok {
			return "newapi"
		}
	}
	if resp, err := client.GetJSON(ctx, "/api/v1/model-plaza"); err == nil {
		root, _ := resp.(map[string]any)
		if _, ok := root["code"]; ok {
			return "sub2api"
		}
	}
	return ""
}

func (m *Manager) candidatesWithClient(ctx context.Context, site *model.Site, client *netx.Client) []string {
	rule := m.Rules().Match(site.Domain)
	name := strings.TrimSpace(site.Adapter)
	if rule.Adapter != "" {
		name = rule.Adapter
	}
	if name == "newapi" || name == "sub2api" {
		return []string{name}
	}
	if client != nil {
		if detected := m.detectAdapter(ctx, client); detected != "" {
			return []string{detected}
		}
	}
	return []string{"newapi", "sub2api"}
}

func clientFingerprint(baseURL string, settings model.Settings, proxy string) string {
	return fmt.Sprintf("%s|%s|%s|%s|%v|%d",
		baseURL, strings.TrimSpace(proxy), strings.TrimSpace(settings.CFImpersonate),
		strings.TrimSpace(settings.Proxy), settings.VerifyTLS, settings.RequestTimeout)
}

func sessionSignature(session string) string {
	if session == "" {
		return ""
	}
	sum := sha1.Sum([]byte(session))
	return hex.EncodeToString(sum[:8])
}

func (m *Manager) evictClient(siteID int64) {
	m.mu.Lock()
	pc, ok := m.clients[siteID]
	if ok {
		delete(m.clients, siteID)
	}
	m.mu.Unlock()
	if ok && pc != nil && pc.client != nil {
		pc.client.Close()
	}
}

func (m *Manager) evictAllClients() {
	m.mu.Lock()
	old := m.clients
	m.clients = map[int64]*pooledClient{}
	m.mu.Unlock()
	for _, pc := range old {
		if pc != nil && pc.client != nil {
			pc.client.Close()
		}
	}
}

func (m *Manager) acquireClient(site *model.Site, settings model.Settings, session string) (*netx.Client, bool, error) {
	proxy := m.proxyForSite(site)
	fp := clientFingerprint(site.BaseURL, settings, proxy)
	sig := sessionSignature(session)
	if site.ID > 0 {
		m.mu.Lock()
		pc := m.clients[site.ID]
		if pc != nil && pc.fingerprint == fp && (sig == "" || pc.sessionSig == sig) {
			m.mu.Unlock()
			return pc.client, true, nil
		}
		if pc != nil {
			delete(m.clients, site.ID)
		}
		m.mu.Unlock()
		if pc != nil && pc.client != nil {
			pc.client.Close()
		}
	}
	client, err := netx.New(site.BaseURL, settings, proxy)
	if err != nil {
		return nil, false, err
	}
	if session != "" {
		client.ImportSession(session)
	}
	if site.ID > 0 {
		m.mu.Lock()
		if prev := m.clients[site.ID]; prev != nil && prev.client != nil {
			prev.client.Close()
		}
		m.clients[site.ID] = &pooledClient{client: client, fingerprint: fp, sessionSig: sig}
		m.mu.Unlock()
		return client, true, nil
	}
	return client, false, nil
}

func (m *Manager) hostGateFor(domain string) *hostGate {
	key := strings.ToLower(strings.TrimSpace(domain))
	if key == "" {
		key = "_default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.hostGates[key]
	if !ok {
		g = &hostGate{}
		m.hostGates[key] = g
	}
	return g
}

func (m *Manager) hostCooldownRemaining(domain string, manual bool) (time.Duration, bool) {
	if manual {
		return 0, false
	}
	g := m.hostGateFor(domain)
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.cooldownUntil.After(now) {
		return g.cooldownUntil.Sub(now).Round(time.Second), true
	}
	return 0, false
}

func (m *Manager) paceHost(ctx context.Context, domain string, manual bool) error {
	g := m.hostGateFor(domain)
	const minSpacing = 250 * time.Millisecond
	g.mu.Lock()
	now := time.Now()
	if !manual && g.cooldownUntil.After(now) {
		rem := g.cooldownUntil.Sub(now).Round(time.Second)
		g.mu.Unlock()
		return fmt.Errorf("同域名处于限流冷却期（剩余 %s），稍后自动续传", rem)
	}
	if manual {
		g.cooldownUntil = time.Time{}
	}
	wait := time.Duration(0)
	if g.nextAt.After(now) {
		wait = g.nextAt.Sub(now)
		g.nextAt = g.nextAt.Add(minSpacing)
	} else {
		g.nextAt = now.Add(minSpacing)
	}
	g.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		if !manual {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.cooldownUntil.After(time.Now()) {
				rem := g.cooldownUntil.Sub(time.Now()).Round(time.Second)
				return fmt.Errorf("同域名处于限流冷却期（剩余 %s），稍后自动续传", rem)
			}
		}
		return nil
	}
}

func (m *Manager) noteHostRateLimit(domain string, cooldown time.Duration) {
	if cooldown <= 0 {
		return
	}
	if cooldown > 30*time.Minute {
		cooldown = 30 * time.Minute
	}
	g := m.hostGateFor(domain)
	target := time.Now().Add(cooldown)
	g.mu.Lock()
	if target.After(g.cooldownUntil) {
		g.cooldownUntil = target
	}
	g.mu.Unlock()
}

func (m *Manager) buildAdapter(ctx context.Context, site *model.Site, session string) (adapters.Adapter, error) {
	settings := m.Settings()
	client, pooled, err := m.acquireClient(site, settings, session)
	if err != nil {
		return nil, err
	}
	rule := m.Rules().Match(site.Domain)
	name := strings.TrimSpace(site.Adapter)
	if rule.Adapter != "" {
		name = rule.Adapter
	}
	if name == "" || name == "auto" {
		if detected := m.detectAdapter(ctx, client); detected != "" {
			name = detected
		} else {
			name = "newapi"
		}
	}
	var adapter adapters.Adapter
	switch name {
	case "sub2api":
		adapter = adapters.NewSub2API(client, site, settings, rule)
	default:
		adapter = adapters.NewNewAPI(client, site, settings, rule)
	}
	if setter, ok := adapter.(interface{ SetProxy(string) }); ok {
		setter.SetProxy(m.proxyForSite(site))
	}
	if p, ok := adapter.(interface{ SetPooled(bool) }); ok {
		p.SetPooled(pooled)
	}
	if b, ok := adapter.(interface{ ApplyRuleHeaders() }); ok {
		b.ApplyRuleHeaders()
	}
	return adapter, nil
}

func (m *Manager) decryptPassword(site *model.Site) string {
	pwd, _ := m.keyring.DecryptBytes(site.PasswordEnc)
	return string(pwd)
}

func (m *Manager) decryptSession(site *model.Site) string {
	session, _ := m.keyring.DecryptBytes(site.SessionEnc)
	return string(session)
}

// MigratePlaintextTokens folds legacy access_token values into the encrypted
// session blob and clears the plaintext column.
func (m *Manager) MigratePlaintextTokens(ctx context.Context) {
	sites, err := m.store.ListSites(ctx)
	if err != nil {
		log.Printf("扫描明文 Access Token 失败: %v", err)
		return
	}
	migrated := 0
	for _, site := range sites {
		token := strings.TrimSpace(string(site.AccessToken))
		if token == "" {
			continue
		}
		enc, err := m.keyring.MigrateAccessToken(site.SessionEnc, []byte(token))
		if err != nil {
			log.Printf("加密站点 %d 的 Access Token 失败: %v", site.ID, err)
			continue
		}
		tokenType := site.TokenType
		if tokenType == "" {
			tokenType = "Bearer"
		}
		if err := m.store.SaveSession(ctx, site.ID, enc, tokenType); err != nil {
			log.Printf("写入站点 %d 的加密会话失败: %v", site.ID, err)
			continue
		}
		migrated++
	}
	if migrated > 0 {
		log.Printf("已迁移 %d 个站点的明文 Access Token 到加密会话", migrated)
	}
}

func (m *Manager) persistSession(ctx context.Context, site *model.Site, adapter adapters.Adapter) {
	session, err := adapter.ExportSession()
	if err != nil || session == "" {
		return
	}
	enc, err := m.keyring.EncryptBytes([]byte(session))
	if err != nil {
		return
	}
	if meta, ok := ctx.Value(loginMetaKey{}).(*loginMeta); !ok || !meta.ready {
		_ = m.store.SaveSession(ctx, site.ID, enc, site.TokenType)
	}
	site.SessionEnc = enc
}

func (m *Manager) loginWithPassword(ctx context.Context, site *model.Site, password string) (adapters.Adapter, *adapters.LoginResult, error) {
	return m.loginWithPasswordAndSeed(ctx, site, password, "")
}

func (m *Manager) loginWithPasswordAndSeed(ctx context.Context, site *model.Site, password, seedSession string) (adapters.Adapter, *adapters.LoginResult, error) {
	settings := m.Settings()
	proxy := m.proxyForSite(site)
	firstClient, err := netx.New(site.BaseURL, settings, proxy)
	if err != nil {
		return nil, nil, err
	}
	if seedSession != "" {
		firstClient.ImportSessionCookies(seedSession)
	} else if stored := m.decryptSession(site); stored != "" {
		firstClient.ImportSessionCookies(stored)
	}
	names := m.candidatesWithClient(ctx, site, firstClient)
	var lastErr error
	for idx, name := range names {
		client := firstClient
		if idx > 0 {
			client, err = netx.New(site.BaseURL, settings, proxy)
			if err != nil {
				return nil, nil, err
			}
			if seedSession != "" {
				client.ImportSessionCookies(seedSession)
			} else if stored := m.decryptSession(site); stored != "" {
				client.ImportSessionCookies(stored)
			}
		}
		rule := m.Rules().Match(site.Domain)
		var adapter adapters.Adapter
		if name == "sub2api" {
			adapter = adapters.NewSub2API(client, site, settings, rule)
		} else {
			adapter = adapters.NewNewAPI(client, site, settings, rule)
		}
		if setter, ok := adapter.(interface{ SetProxy(string) }); ok {
			setter.SetProxy(proxy)
		}
		if b, ok := adapter.(interface{ ApplyRuleHeaders() }); ok {
			b.ApplyRuleHeaders()
		}
		result, err := adapter.Login(ctx, site.Account, password)
		if err == nil && result != nil {
			site.Adapter = result.Adapter
			if result.SiteName != "" {
				site.Name = result.SiteName
			}
			if result.SiteAvatar != "" {
				site.Avatar = result.SiteAvatar
			}
			if result.QuotaPerUnit > 0 {
				site.QuotaPerUnit = result.QuotaPerUnit
			}
			m.saveLoginMeta(ctx, site.ID, result.Adapter, result.SiteName, result.SiteAvatar, result.QuotaPerUnit)
			m.persistSession(ctx, site, adapter)
			return adapter, result, nil
		}
		lastErr = err
		if idx == 0 && len(names) > 1 {
			if exported, expErr := adapter.ExportSession(); expErr == nil && exported != "" {
				seedSession = exported
			}
		}
		adapter.Close()
	}
	if lastErr == nil {
		lastErr = errors.New("登录失败")
	}
	return nil, nil, lastErr
}

type loginPrimeOptions struct {
	PreferSession bool
}

func (m *Manager) LoginAndPrime(ctx context.Context, id int64) error {
	return m.loginAndPrimeWithOptions(ctx, id, loginPrimeOptions{})
}

func (m *Manager) loginAndPrimeWithOptions(ctx context.Context, id int64, opts loginPrimeOptions) (retErr error) {
	lock := m.siteLock(id)
	if !lock.TryLock() {
		return errors.New("该站点正在同步中")
	}
	defer lock.Unlock()
	return m.loginAndPrimeLocked(ctx, id, opts)
}

// loginAndPrimeLocked requires the caller to hold the site's lock.
func (m *Manager) loginAndPrimeLocked(ctx context.Context, id int64, opts loginPrimeOptions) (retErr error) {
	ctx = context.WithValue(ctx, loginMetaKey{}, &loginMeta{})
	runID, _ := m.store.StartSyncRun(ctx, "login", &id)
	ctx = context.WithValue(ctx, syncRunKey{}, runID)
	defer func() { finishRun(ctx, m.store, runID, retErr) }()

	start := time.Now()
	reqCounter := &netx.RequestCounter{}
	ctx = netx.WithRequestCounter(ctx, reqCounter)

	site, err := m.store.GetSite(ctx, id)
	if err != nil {
		return fmt.Errorf("读取站点 %d: %w", id, err)
	}
	if site == nil {
		return errors.New("站点不存在")
	}
	password := m.decryptPassword(site)
	storedSession := m.decryptSession(site)
	var seedSession string
	if password == "" || (opts.PreferSession && storedSession != "") {
		adapter, buildErr := m.buildAdapter(ctx, site, storedSession)
		if buildErr == nil {
			ov, ovErr := adapter.FetchOverview(ctx)
			if ovErr == nil && ov != nil {
				m.recordSessionLoginMeta(ctx, site, adapter)
				res, collectErr := m.collectWithOverview(ctx, site, adapter, ov, SyncOptions{Models: true})
				adapter.Close()
				if res != nil {
					res.Requests = reqCounter.Total.Load()
					res.DurationMS = time.Since(start).Milliseconds()
				}
				logSiteSyncSummary(site, res, collectErr)
				return collectErr
			}
			if exported, expErr := adapter.ExportSession(); expErr == nil && exported != "" {
				seedSession = exported
			}
			adapter.Close()
			if password == "" {
				if ovErr == nil {
					ovErr = errors.New("Cookie 或 Access Token 无效，请重新导入")
				}
				// Session invalid / expired but the site is reachable: fall back
				// to the public information instead of a hard failure.
				if pub, pubErr := m.syncPublicInfoLocked(ctx, site, reqCounter); pubErr == nil && pub != nil {
					pub.DurationMS = time.Since(start).Milliseconds()
					pub.Message = strings.TrimSpace("会话无效（" + ovErr.Error() + "），已同步公开信息")
					_ = m.store.UpdateSiteSyncState(ctx, site.ID, "expired", pub.Message, site.CheckinEnabled, site.CheckedInToday, site.LastCheckinDay)
					logSiteSyncSummary(site, pub, nil)
					return nil
				}
				_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", ovErr.Error(), false, false, "")
				logSiteSyncSummary(site, &SyncResult{
					SiteID: site.ID, Requests: reqCounter.Total.Load(), SyncMode: "error",
					DurationMS: time.Since(start).Milliseconds(),
				}, ovErr)
				return ovErr
			}
		} else if password == "" {
			_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", buildErr.Error(), false, false, "")
			logSiteSyncSummary(site, &SyncResult{
				SiteID: site.ID, Requests: reqCounter.Total.Load(), SyncMode: "error",
				DurationMS: time.Since(start).Milliseconds(),
			}, buildErr)
			return buildErr
		}
	}
	adapter, result, err := m.loginWithPasswordAndSeed(ctx, site, password, seedSession)
	if err != nil {
		_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", err.Error(), false, false, "")
		logSiteSyncSummary(site, &SyncResult{
			SiteID: site.ID, Requests: reqCounter.Total.Load(), SyncMode: "error",
			DurationMS: time.Since(start).Milliseconds(),
		}, err)
		return err
	}
	defer adapter.Close()
	res, err := m.collectWithOverview(ctx, site, adapter, result.Overview, SyncOptions{Models: true})
	if res != nil {
		res.Requests = reqCounter.Total.Load()
		res.DurationMS = time.Since(start).Milliseconds()
	}
	logSiteSyncSummary(site, res, err)
	return err
}

func (m *Manager) recordSessionLoginMeta(ctx context.Context, site *model.Site, adapter adapters.Adapter) {
	name, avatar, quotaPerUnit := site.Name, site.Avatar, site.QuotaPerUnit
	if meta, ok := adapter.(interface {
		FetchSiteMeta(context.Context) (string, string, float64)
	}); ok && (name == "" || avatar == "" || quotaPerUnit <= 0) {
		fetchedName, fetchedAvatar, fetchedQuota := meta.FetchSiteMeta(ctx)
		if name == "" {
			name = fetchedName
		}
		if avatar == "" {
			avatar = fetchedAvatar
		}
		if fetchedQuota > 0 {
			quotaPerUnit = fetchedQuota
		}
	}
	site.Adapter = adapter.Name()
	if name != "" {
		site.Name = name
	}
	if avatar != "" {
		site.Avatar = avatar
	}
	if quotaPerUnit > 0 {
		site.QuotaPerUnit = quotaPerUnit
	}
	m.saveLoginMeta(ctx, site.ID, site.Adapter, name, avatar, quotaPerUnit)
}

func (m *Manager) SyncSite(ctx context.Context, id int64, opts SyncOptions) (result *SyncResult, retErr error) {
	lock := m.siteLock(id)
	if !lock.TryLock() {
		return nil, errors.New("该站点正在同步中")
	}
	defer lock.Unlock()
	return m.syncSiteLocked(ctx, id, opts)
}

// syncSiteLocked requires the caller to hold the site's lock.
func (m *Manager) syncSiteLocked(ctx context.Context, id int64, opts SyncOptions) (result *SyncResult, retErr error) {
	ctx = context.WithValue(ctx, loginMetaKey{}, &loginMeta{})
	runID, _ := m.store.StartSyncRun(ctx, "sync", &id)
	ctx = context.WithValue(ctx, syncRunKey{}, runID)
	defer func() { finishRun(ctx, m.store, runID, retErr) }()
	site, err := m.store.GetSite(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("读取站点 %d: %w", id, err)
	}
	if site == nil {
		return nil, errors.New("站点不存在")
	}
	if !opts.Models {
		if hasModels, err := m.store.HasSiteModels(ctx, site.ID); err == nil && !hasModels {
			opts.Models = true
		}
	}
	start := time.Now()
	reqCounter := &netx.RequestCounter{}
	ctx = netx.WithRequestCounter(ctx, reqCounter)

	adapter, err := m.buildAdapter(ctx, site, m.decryptSession(site))
	if err != nil {
		logSiteSyncSummary(site, &SyncResult{
			SiteID: site.ID, Requests: reqCounter.Total.Load(), SyncMode: "error",
			DurationMS: time.Since(start).Milliseconds(),
		}, err)
		return nil, err
	}
	ov, err := adapter.FetchOverview(ctx)
	if err == nil && ov != nil {
		result, syncErr := m.collectWithOverview(ctx, site, adapter, ov, opts)
		adapter.Close()
		if !errors.Is(syncErr, adapters.ErrUnauthorized) {
			if result != nil {
				result.Requests = reqCounter.Total.Load()
				result.DurationMS = time.Since(start).Milliseconds()
			}
			logSiteSyncSummary(site, result, syncErr)
			return result, syncErr
		}
		err = syncErr
	}
	var seedSession string
	if exported, expErr := adapter.ExportSession(); expErr == nil && exported != "" {
		seedSession = exported
	}
	adapter.Close()
	if err != nil && !errors.Is(err, adapters.ErrUnauthorized) {
		// Transient failures (429 / 5xx / timeout) must not throw away the
		// public information the site still exposes.
		if pub, pubErr := m.syncPublicInfoLocked(ctx, site, reqCounter); pubErr == nil && pub != nil {
			pub.Message = strings.TrimSpace("账号信息暂不可用：" + err.Error() + "；已同步公开信息")
			if pub.DurationMS == 0 {
				pub.DurationMS = time.Since(start).Milliseconds()
			}
			pub.OK = false
			_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", err.Error(), site.CheckinEnabled, site.CheckedInToday, site.LastCheckinDay)
			logSiteSyncSummary(site, pub, err)
			return pub, err
		}
		// Do not hammer login endpoints (which carry strict rate limits / Turnstile)
		// on transient 429 / 5xx / timeout errors.
		_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", err.Error(), site.CheckinEnabled, site.CheckedInToday, site.LastCheckinDay)
		logSiteSyncSummary(site, &SyncResult{
			SiteID: site.ID, Requests: reqCounter.Total.Load(), SyncMode: "error",
			DurationMS: time.Since(start).Milliseconds(),
		}, err)
		return nil, err
	}
	m.evictClient(site.ID)
	password := m.decryptPassword(site)
	if password == "" {
		// No stored password: keep the site as an anonymous public entry
		// instead of failing hard. Branding and the model plaza still sync.
		if pub, pubErr := m.syncPublicInfoLocked(ctx, site, reqCounter); pubErr == nil && pub != nil {
			pub.Message = strings.TrimSpace("未登录（无密码 / 会话），已同步公开信息")
			if pub.DurationMS == 0 {
				pub.DurationMS = time.Since(start).Milliseconds()
			}
			logSiteSyncSummary(site, pub, nil)
			return pub, nil
		}
		msg := "登录状态失效，且未保存密码，请重新导入 Cookie"
		_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", msg, false, false, "")
		errMissing := errors.New(msg)
		logSiteSyncSummary(site, &SyncResult{
			SiteID: site.ID, Requests: reqCounter.Total.Load(), SyncMode: "error",
			DurationMS: time.Since(start).Milliseconds(),
		}, errMissing)
		return nil, errMissing
	}
	adapter2, loginRes, loginErr := m.loginWithPasswordAndSeed(ctx, site, password, seedSession)
	if loginErr != nil {
		if pub, pubErr := m.syncPublicInfoLocked(ctx, site, reqCounter); pubErr == nil && pub != nil {
			pub.Message = strings.TrimSpace("登录失败：" + loginErr.Error() + "；已同步公开信息")
			if pub.DurationMS == 0 {
				pub.DurationMS = time.Since(start).Milliseconds()
			}
			pub.OK = false
			_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", loginErr.Error(), site.CheckinEnabled, site.CheckedInToday, site.LastCheckinDay)
			logSiteSyncSummary(site, pub, loginErr)
			return pub, loginErr
		}
		_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", loginErr.Error(), false, false, "")
		logSiteSyncSummary(site, &SyncResult{
			SiteID: site.ID, Requests: reqCounter.Total.Load(), SyncMode: "error",
			DurationMS: time.Since(start).Milliseconds(),
		}, loginErr)
		return nil, loginErr
	}
	opts.Models = true
	opts.retriedAuth = true
	var loginOv *adapters.Overview
	if loginRes != nil {
		loginOv = loginRes.Overview
	}
	result, syncErr := m.collectWithOverview(ctx, site, adapter2, loginOv, opts)
	adapter2.Close()
	if result != nil {
		result.Requests = reqCounter.Total.Load()
		result.DurationMS = time.Since(start).Milliseconds()
	}
	logSiteSyncSummary(site, result, syncErr)
	return result, syncErr
}

func (m *Manager) collectWithOverview(ctx context.Context, site *model.Site, adapter adapters.Adapter, overview *adapters.Overview, opts SyncOptions) (*SyncResult, error) {
	settings := m.Settings()
	rate := site.CurrencyRate
	if rate <= 0 {
		rate = 1
	}
	result := &SyncResult{SiteID: site.ID, OK: false}
	if overview == nil {
		var err error
		overview, err = adapter.FetchOverview(ctx)
		if err != nil {
			_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", err.Error(), site.CheckinEnabled, site.CheckedInToday, site.LastCheckinDay)
			return result, err
		}
	}
	if site.Adapter == "" || site.Adapter == "auto" {
		site.Adapter = adapter.Name()
		_ = m.store.UpdateSiteAdapter(ctx, site.ID, site.Adapter)
	}
	checkin, _ := adapter.FetchCheckin(ctx)
	if checkin != nil && checkin.Enabled && settings.AutoCheckin && !checkin.CheckedIn {
		if res, err := adapter.DoCheckin(ctx); err == nil && res != nil && res.Success {
			if again, err := adapter.FetchCheckin(ctx); err == nil && again != nil {
				checkin = again
			}
			if freshOv, err := adapter.FetchOverview(ctx); err == nil && freshOv != nil {
				overview = freshOv
			}
		}
	}
	totals, totalsErr := adapter.FetchTotals(ctx)
	today := time.Now().Format("2006-01-02")
	weekStart := time.Now().AddDate(0, 0, -6).Format("2006-01-02")

	var warnings []string
	if opts.Models {
		if prices, err := adapter.FetchModels(ctx); err != nil {
			log.Printf("[sync] site=%d fetch models failed: %v", site.ID, err)
			warnings = append(warnings, "模型同步失败: "+err.Error())
		} else {
			models := m.tagModels(prices)
			if err := m.store.ReplaceModels(ctx, site.ID, models); err != nil {
				log.Printf("[sync] site=%d save models failed: %v", site.ID, err)
				warnings = append(warnings, "模型入库失败: "+err.Error())
			} else {
				result.ModelsUpdated = len(models)
			}
		}
	}

	reqCounter := netx.RequestCounterFromContext(ctx)
	if reqCounter == nil {
		reqCounter = &netx.RequestCounter{}
		ctx = netx.WithRequestCounter(ctx, reqCounter)
	}
	beforeLogReqs := reqCounter.Total.Load()
	logStats, logsErr := m.syncSiteLogs(ctx, site, adapter, opts, settings, rate)
	result.LogRequests = reqCounter.Total.Load() - beforeLogReqs
	result.Requests = reqCounter.Total.Load()
	if logStats != nil {
		result.LogsInserted = logStats.EntriesInserted
		result.LogsFetched = logStats.EntriesFetched
		result.PagesFetched = logStats.PagesFetched
		result.PageBudget = logStats.PageBudget
		result.RangeStart = logStats.RangeStart
		result.RangeEnd = logStats.RangeEnd
		result.SyncMode = logStats.Mode
		result.PendingSlices = logStats.PendingSlices
	}
	if logsErr != nil {
		if errors.Is(logsErr, adapters.ErrUnauthorized) && !opts.retriedAuth {
			m.persistSession(ctx, site, adapter)
			return result, adapters.ErrUnauthorized
		}
		warnings = append(warnings, "调用记录同步失败: "+logsErr.Error())
	}

	if totalsErr != nil {
		totals = &adapters.Totals{}
		fallbackToday := 0.0
		fallbackWeek := 0.0
		if rows, err := m.store.DailyBySite(ctx, weekStart, today); err == nil {
			for _, row := range rows {
				if row.SiteID != site.ID {
					continue
				}
				fallbackWeek += row.Cost
				if row.Day == today {
					fallbackToday += row.Cost
				}
			}
		}
		totals.Today = fallbackToday / rate
		totals.Week = fallbackWeek / rate
		totals.Total = overview.UsedQuota / maxFloat(site.QuotaPerUnit, 1)
		totals.RequestCount = overview.RequestCount
	}
	if totals.Total == 0 && overview.UsedQuota > 0 {
		totals.Total = overview.UsedQuota / maxFloat(site.QuotaPerUnit, 1)
	}

	balance := overview.Balance
	if balance == 0 && overview.Quota > 0 {
		balance = overview.Quota / maxFloat(site.QuotaPerUnit, 1)
	}
	checkedIn := false
	checkinEnabled := overview.CheckinEnabled
	if checkin != nil {
		checkinEnabled = checkin.Enabled
		checkedIn = checkin.CheckedIn
	}
	lastCheckinDay := site.LastCheckinDay
	if checkedIn {
		lastCheckinDay = today
	}
	snap := &model.Snapshot{
		SiteID:         site.ID,
		TS:             store.NowISO(),
		Balance:        balance,
		BalanceCNY:     balance * rate,
		Quota:          overview.Quota,
		UsedQuota:      overview.UsedQuota,
		TodayUsed:      totals.Today,
		TodayUsedCNY:   totals.Today * rate,
		WeekUsed:       totals.Week,
		WeekUsedCNY:    totals.Week * rate,
		TotalUsed:      totals.Total,
		TotalUsedCNY:   totals.Total * rate,
		RequestCount:   totals.RequestCount,
		CheckinEnabled: checkinEnabled,
		CheckedInToday: checkedIn,
		RawJSON:        "{}",
	}
	status := "active"
	lastError := strings.Join(warnings, "；")
	session, sessionErr := adapter.ExportSession()
	var sessionEnc []byte
	if sessionErr == nil && session != "" {
		sessionEnc, sessionErr = m.keyring.EncryptBytes([]byte(session))
	}
	if err := m.store.WithTx(ctx, func(tx store.Store) error {
		if err := tx.InsertSnapshot(ctx, snap); err != nil {
			return fmt.Errorf("保存站点 %d 的同步快照: %w", site.ID, err)
		}
		if meta, ok := ctx.Value(loginMetaKey{}).(*loginMeta); ok && meta.ready {
			if err := tx.UpdateSiteAfterLogin(ctx, site.ID, meta.adapter, meta.name, meta.avatar, meta.quota); err != nil {
				return err
			}
		}
		if err := tx.UpdateSiteSyncState(ctx, site.ID, status, lastError, checkinEnabled, checkedIn, lastCheckinDay); err != nil {
			return fmt.Errorf("更新站点 %d 的同步状态: %w", site.ID, err)
		}
		if sessionErr == nil && len(sessionEnc) > 0 {
			return tx.SaveSession(ctx, site.ID, sessionEnc, site.TokenType)
		}
		return nil
	}); err != nil {
		return result, err
	}
	if sessionErr == nil && len(sessionEnc) > 0 {
		site.SessionEnc = sessionEnc
	}
	result.OK = true
	result.Message = lastError
	return result, nil
}

// SyncPublicInfo refreshes everything a site exposes without credentials:
// display name, avatar, quota unit and the model plaza. Anonymous sites (no
// password / token) and sites whose session expired keep working this way
// instead of being discarded.
func (m *Manager) SyncPublicInfo(ctx context.Context, id int64) (*SyncResult, error) {
	return m.runPublicInfo(ctx, id, false)
}

// refreshModelSquare shares the public collector without changing the manual
// SyncPublicInfo contract or marking a logged-in account as expired.
func (m *Manager) refreshModelSquare(ctx context.Context, id int64) (*SyncResult, error) {
	return m.runPublicInfo(ctx, id, true)
}

// background preserves account state and treats plaza warnings as failures.
// A nil result and nil error means the site was busy or disabled and skipped.
func (m *Manager) runPublicInfo(ctx context.Context, id int64, background bool) (*SyncResult, error) {
	lock := m.siteLock(id)
	if !lock.TryLock() {
		if background {
			return nil, nil
		}
		return nil, errors.New("该站点正在同步中")
	}
	defer lock.Unlock()
	site, err := m.store.GetSite(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("读取站点 %d: %w", id, err)
	}
	if site == nil {
		return nil, errors.New("站点不存在")
	}
	if background && site.Status == "disabled" {
		return nil, nil
	}
	runID, _ := m.store.StartSyncRun(ctx, "public", &id)
	var retErr error
	defer func() { finishRun(ctx, m.store, runID, retErr) }()
	start := time.Now()
	reqCounter := &netx.RequestCounter{}
	ctx = netx.WithRequestCounter(ctx, reqCounter)
	result, err := m.collectPublicInfoLocked(ctx, site, reqCounter, background)
	if background && err != nil {
		if saveErr := m.store.UpdateSiteLastError(ctx, id, err.Error()); saveErr != nil {
			log.Printf("[scheduler] model-square: site=%d save last_error: %v", id, saveErr)
		}
	}
	if err != nil {
		retErr = err
		return nil, err
	}
	result.DurationMS = time.Since(start).Milliseconds()
	logSiteSyncSummary(site, result, nil)
	return result, nil
}

// syncPublicInfoLocked performs the credential-free sync for callers that
// already hold the site lock (SyncSite) and for SyncPublicInfo itself.
func (m *Manager) syncPublicInfoLocked(ctx context.Context, site *model.Site, reqCounter *netx.RequestCounter) (*SyncResult, error) {
	return m.collectPublicInfoLocked(ctx, site, reqCounter, false)
}

func (m *Manager) collectPublicInfoLocked(ctx context.Context, site *model.Site, reqCounter *netx.RequestCounter, background bool) (*SyncResult, error) {
	adapter, err := m.buildAdapter(ctx, site, m.decryptSession(site))
	if err != nil {
		return nil, err
	}
	defer adapter.Close()
	if reqCounter == nil {
		reqCounter = &netx.RequestCounter{}
	}
	result := &SyncResult{SiteID: site.ID, OK: true, SyncMode: "public"}
	warnings := m.collectPublicInfo(ctx, site, adapter, result)
	result.Requests = reqCounter.Total.Load()
	result.Message = strings.Join(warnings, "；")
	if background {
		m.persistSession(ctx, site, adapter)
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("刷新站点 %d 模型广场: %w", site.ID, err)
		}
		if len(warnings) > 0 {
			return nil, fmt.Errorf("刷新站点 %d 模型广场: %s", site.ID, result.Message)
		}
		if err := m.store.UpdateSiteLastError(ctx, site.ID, ""); err != nil {
			return nil, fmt.Errorf("更新站点 %d 模型广场状态: %w", site.ID, err)
		}
		return result, nil
	}
	status := "anonymous"
	if len(site.SessionEnc) > 0 {
		status = "expired"
	}
	_ = m.store.UpdateSiteSyncState(ctx, site.ID, status, result.Message, site.CheckinEnabled, site.CheckedInToday, site.LastCheckinDay)
	m.persistSession(ctx, site, adapter)
	return result, nil
}

// collectPublicInfo performs the credential-free part of a sync and returns
// human readable warnings. Branding is persisted so the site card shows the
// real name / icon, and the plaza prices are refreshed for every visitor.
func (m *Manager) collectPublicInfo(ctx context.Context, site *model.Site, adapter adapters.Adapter, result *SyncResult) []string {
	warnings := []string{}
	name, avatar, quotaPerUnit := site.Name, site.Avatar, site.QuotaPerUnit
	if meta, ok := adapter.(interface {
		FetchSiteMeta(context.Context) (string, string, float64)
	}); ok {
		fetchedName, fetchedAvatar, fetchedQuota := meta.FetchSiteMeta(ctx)
		if fetchedName != "" {
			name = fetchedName
		}
		if fetchedAvatar != "" {
			avatar = fetchedAvatar
		}
		if fetchedQuota > 0 {
			quotaPerUnit = fetchedQuota
		}
	}
	if name != site.Name || avatar != site.Avatar || quotaPerUnit != site.QuotaPerUnit {
		_ = m.store.UpdateSitePublicMeta(ctx, site.ID, name, avatar, quotaPerUnit)
		site.Name, site.Avatar, site.QuotaPerUnit = name, avatar, quotaPerUnit
	}
	if prices, err := adapter.FetchModels(ctx); err != nil {
		warnings = append(warnings, "模型广场同步失败: "+err.Error())
	} else {
		models := m.tagModels(prices)
		if err := m.store.ReplaceModels(ctx, site.ID, models); err != nil {
			warnings = append(warnings, "模型入库失败: "+err.Error())
		} else {
			result.ModelsUpdated = len(models)
		}
	}
	if site.Adapter == "" || site.Adapter == "auto" {
		site.Adapter = adapter.Name()
		_ = m.store.UpdateSiteAdapter(ctx, site.ID, site.Adapter)
	}
	return warnings
}

const (
	minIncrementalOverlap int64 = 15
	maxIncrementalOverlap int64 = 60
	defaultLogSliceSpan   int64 = 7 * 24 * 3600
	sliceBoundaryOverlap  int64 = 60
)

type logSyncStats struct {
	Mode            string
	PagesFetched    int
	PageBudget      int
	EntriesFetched  int
	EntriesInserted int
	RangeStart      int64
	RangeEnd        int64
	hasRange        bool
	PendingSlices   int
}

func (s *logSyncStats) recordRange(startTS, endTS int64) {
	if !s.hasRange {
		s.RangeStart = startTS
		s.RangeEnd = endTS
		s.hasRange = true
		return
	}
	if startTS < s.RangeStart {
		s.RangeStart = startTS
	}
	if endTS > s.RangeEnd {
		s.RangeEnd = endTS
	}
}

func computeIncrementalOverlap(settings model.Settings, elapsed int64) int64 {
	intervalSec := int64(settings.SyncIntervalMinutes) * 60
	if intervalSec <= 0 {
		intervalSec = 300
	}
	basis := intervalSec
	if elapsed > 0 && elapsed < basis {
		basis = elapsed
	}
	overlap := basis / 10
	if overlap < minIncrementalOverlap {
		overlap = minIncrementalOverlap
	}
	if overlap > maxIncrementalOverlap {
		overlap = maxIncrementalOverlap
	}
	return overlap
}

func formatLogRange(startTS, endTS int64) string {
	if startTS <= 0 && endTS <= 0 {
		return "none"
	}
	fmtTS := func(ts int64) string {
		if ts <= 0 {
			return "0"
		}
		return time.Unix(ts, 0).Local().Format("2006-01-02T15:04:05")
	}
	span := endTS - startTS
	if span < 0 {
		span = 0
	}
	return fmt.Sprintf("%s~%s(%s)", fmtTS(startTS), fmtTS(endTS), (time.Duration(span) * time.Second).String())
}

func logSiteSyncSummary(site *model.Site, res *SyncResult, err error) {
	if site == nil {
		return
	}
	label := site.Domain
	if label == "" {
		label = site.BaseURL
	}
	if res == nil {
		log.Printf("[sync] site=%d(%s) ok=false err=%v", site.ID, label, err)
		return
	}
	mode := res.SyncMode
	if mode == "" {
		mode = "unknown"
	}
	log.Printf("[sync] site=%d(%s) ok=%v mode=%s reqs=%d(logs=%d) pages=%d/%d fetched=%d inserted=%d range=%s pending=%d dur=%dms",
		site.ID, label, res.OK, mode, res.Requests, res.LogRequests,
		res.PagesFetched, res.PageBudget, res.LogsFetched, res.LogsInserted,
		formatLogRange(res.RangeStart, res.RangeEnd), res.PendingSlices, res.DurationMS)
}

func (m *Manager) syncSiteLogs(ctx context.Context, site *model.Site, adapter adapters.Adapter, opts SyncOptions, settings model.Settings, rate float64) (stats *logSyncStats, retErr error) {
	stats = &logSyncStats{}
	cursor, err := m.store.GetLogCursor(ctx, site.ID)
	if err != nil {
		return stats, fmt.Errorf("读取站点 %d 的日志游标: %w", site.ID, err)
	}
	var pending []model.UsageRecord
	dirty := false
	// Fetch outside the write transaction. Persist the bounded round together,
	// including partial results and the continuation cursor when fetching fails.
	defer func() {
		if !dirty && len(pending) == 0 {
			return
		}
		inserted := 0
		err := m.store.WithTx(ctx, func(tx store.Store) error {
			var err error
			inserted, err = tx.InsertUsage(ctx, site.ID, pending)
			if err != nil {
				return err
			}
			if err = tx.SaveLogCursor(ctx, cursor); err != nil {
				return err
			}
			if runID, ok := ctx.Value(syncRunKey{}).(int64); ok && runID > 0 {
				status, message := "success", ""
				if retErr != nil {
					status, message = "error", retErr.Error()
				}
				return tx.FinishSyncRun(ctx, runID, status, message)
			}
			return nil
		})
		if err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("保存站点 %d 的日志批次: %w", site.ID, err))
			return
		}
		stats.EntriesInserted += inserted
	}()
	saveCursor := func() error {
		stats.PendingSlices = len(cursor.PendingSlices)
		if len(pending) > 0 {
			dirty = true
			return nil
		}
		if err := m.store.SaveLogCursor(ctx, cursor); err != nil {
			return fmt.Errorf("保存站点 %d 的日志游标: %w", site.ID, err)
		}
		return nil
	}
	now := time.Now().Unix()
	if !opts.Manual && !opts.ForceBackfill && cursor.CooldownUntil > now {
		stats.Mode = "cooldown"
		stats.PendingSlices = len(cursor.PendingSlices)
		return stats, fmt.Errorf("触发限流冷却，将于 %s 后自动续传", time.Unix(cursor.CooldownUntil, 0).Local().Format("15:04:05"))
	}
	if rem, cooled := m.hostCooldownRemaining(site.Domain, opts.Manual || opts.ForceBackfill); cooled {
		stats.Mode = "cooldown"
		stats.PendingSlices = len(cursor.PendingSlices)
		return stats, fmt.Errorf("同域名处于限流冷却期（剩余 %s），稍后自动续传", rem)
	}

	syncAnchor := now
	queryUntil := now + 60
	backfillDays := settings.LogBackfillDays
	if backfillDays <= 0 {
		backfillDays = 30
	}

	incBudget := settings.MaxPagesPerSync
	if incBudget <= 0 {
		incBudget = 5
	}
	isInitialBackfill := opts.ForceBackfill || (cursor.WatermarkTS == 0 && len(cursor.PendingSlices) == 0)
	allowBackfillBudget := isInitialBackfill || (opts.Manual && !cursor.BackfillDone)
	pageBudget := incBudget
	if allowBackfillBudget && pageBudget < 40 {
		pageBudget = 40
	}
	stats.PageBudget = pageBudget

	if isInitialBackfill {
		fromTS := now - int64(backfillDays)*86400
		if fromTS < 0 {
			fromTS = 0
		}
		cursor.PendingSlices = adapters.BuildLogSlices(fromTS, queryUntil, defaultLogSliceSpan, sliceBoundaryOverlap)
		cursor.HeadTS = syncAnchor
		cursor.BackfillDone = false
		if opts.ForceBackfill {
			stats.Mode = "force_backfill"
		} else {
			stats.Mode = "backfill"
		}
		// Persist initial slices immediately so an error/cancel never causes a
		// later round with WatermarkTS==0 to rebuild the full 30-day backfill.
		if err := saveCursor(); err != nil {
			return stats, err
		}
	} else if len(cursor.PendingSlices) == 0 {
		elapsed := syncAnchor - cursor.WatermarkTS
		overlap := computeIncrementalOverlap(settings, elapsed)
		since := cursor.WatermarkTS - overlap
		if since < 0 {
			since = 0
		}
		cursor.PendingSlices = adapters.BuildLogSlices(since, queryUntil, defaultLogSliceSpan, sliceBoundaryOverlap)
		cursor.HeadTS = syncAnchor
		stats.Mode = "incremental"
	} else {
		stats.Mode = "resume"
		if syncAnchor > cursor.HeadTS {
			elapsed := syncAnchor - cursor.HeadTS
			overlap := computeIncrementalOverlap(settings, elapsed)
			headSince := cursor.HeadTS - overlap
			if headSince < 0 {
				headSince = 0
			}
			first := cursor.PendingSlices[0]
			if !first.Partial && first.NextPage <= 1 && !first.ForceZeroSince && first.EndTS >= cursor.HeadTS {
				if queryUntil-first.StartTS <= defaultLogSliceSpan {
					cursor.PendingSlices[0].EndTS = queryUntil
				} else {
					headStart := first.EndTS
					if headStart < headSince {
						headStart = headSince
					}
					headSlices := adapters.BuildLogSlices(headStart, queryUntil, defaultLogSliceSpan, sliceBoundaryOverlap)
					cursor.PendingSlices = append(headSlices, cursor.PendingSlices...)
				}
				cursor.HeadTS = syncAnchor
				if err := saveCursor(); err != nil {
					return stats, err
				}
			} else if first.NextPage > 1 || syncAnchor > first.EndTS {
				headStart := headSince
				if (first.NextPage <= 1 || first.ForceZeroSince) && first.EndTS > headStart {
					headStart = first.EndTS
				}
				if queryUntil > headStart {
					headSlices := adapters.BuildLogSlices(headStart, queryUntil, defaultLogSliceSpan, sliceBoundaryOverlap)
					cursor.PendingSlices = append(headSlices, cursor.PendingSlices...)
				}
				cursor.HeadTS = syncAnchor
				if err := saveCursor(); err != nil {
					return stats, err
				}
			}
		}
	}

	insertEntries := func(entries []adapters.LogEntry) (int, error) {
		if len(entries) == 0 {
			return 0, nil
		}
		records := make([]model.UsageRecord, 0, len(entries))
		for _, entry := range entries {
			ts := entry.TS
			if ts == 0 {
				ts = time.Now().Unix()
			}
			day := time.Unix(ts, 0).Local().Format("2006-01-02")
			records = append(records, model.UsageRecord{
				SiteID: site.ID, ExtID: entry.ExtID, TS: ts, Day: day, Model: entry.Model,
				Quota: entry.Quota, Cost: entry.CostSite * rate,
				PromptTokens: entry.PromptTokens, CompletionTokens: entry.CompletionTokens,
				TokenName: entry.TokenName, RequestID: entry.RequestID, RawJSON: entry.RawJSON,
			})
		}
		pending = append(pending, records...)
		dirty = true
		return 0, nil
	}

	fetcher, ok := adapter.(adapters.LogWindowFetcher)
	if !ok {
		sl := cursor.PendingSlices[0]
		since := sl.StartTS
		if len(cursor.PendingSlices) > 1 {
			since = cursor.PendingSlices[len(cursor.PendingSlices)-1].StartTS
		}
		stats.recordRange(since, queryUntil)
		logs, fetchErr := adapter.FetchLogs(ctx, since, queryUntil, settings.LogPageSize, pageBudget)
		stats.EntriesFetched += len(logs)
		ins, insErr := insertEntries(logs)
		stats.EntriesInserted += ins
		if insErr != nil {
			return stats, errors.Join(insErr, saveCursor())
		}
		if fetchErr != nil {
			return stats, errors.Join(fetchErr, saveCursor())
		}
		cursor.PendingSlices = nil
		if cursor.HeadTS > cursor.WatermarkTS {
			cursor.WatermarkTS = cursor.HeadTS
		}
		cursor.BackfillDone = true
		if err := saveCursor(); err != nil {
			return stats, err
		}
		site.LastLogTS = cursor.WatermarkTS
		stats.PendingSlices = 0
		return stats, nil
	}

	for len(cursor.PendingSlices) > 0 && pageBudget > 0 {
		if err := m.paceHost(ctx, site.Domain, opts.Manual || opts.ForceBackfill); err != nil {
			return stats, errors.Join(err, saveCursor())
		}
		cur := cursor.PendingSlices[0]
		if cur.NextPage < 1 {
			cur.NextPage = 1
		}
		stats.recordRange(cur.StartTS, cur.EndTS)
		res, fetchErr := fetcher.FetchLogWindow(ctx, adapters.LogWindowRequest{
			Since:          cur.StartTS,
			Until:          cur.EndTS,
			PageSize:       settings.LogPageSize,
			StartPage:      cur.NextPage,
			MaxPages:       pageBudget,
			ForceZeroSince: cur.ForceZeroSince,
		})
		if res != nil {
			stats.PagesFetched += res.PagesFetched
			stats.EntriesFetched += len(res.Entries)
			if len(res.Entries) > 0 {
				ins, insErr := insertEntries(res.Entries)
				stats.EntriesInserted += ins
				if insErr != nil {
					return stats, errors.Join(insErr, saveCursor())
				}
			}
			pageBudget -= res.PagesFetched
		}

		if errors.Is(fetchErr, adapters.ErrLogRangeLimit) && !cur.ForceZeroSince {
			if cur.EndTS-cur.StartTS > 86400 {
				mid := cur.StartTS + (cur.EndTS-cur.StartTS)/2
				split := []model.LogSlice{
					{StartTS: mid, EndTS: cur.EndTS, NextPage: 1},
					{StartTS: cur.StartTS, EndTS: mid + sliceBoundaryOverlap, NextPage: 1},
				}
				cursor.PendingSlices = append(split, cursor.PendingSlices[1:]...)
				if err := saveCursor(); err != nil {
					return stats, err
				}
				continue
			}
			// new-api enforces max_range_days >= 1 day; if <=1d still fails, the
			// server rejects non-zero start_timestamp. Merge any contiguous pending
			// slices so we scan downward once with start_timestamp=0 without
			// repeating ErrLogRangeLimit probes on each remaining slice.
			contiguousMinStart := cur.StartTS
			contiguousEndIdx := 0
			for idx := 1; idx < len(cursor.PendingSlices); idx++ {
				prevStart := cursor.PendingSlices[idx-1].StartTS
				next := cursor.PendingSlices[idx]
				if next.EndTS < prevStart-sliceBoundaryOverlap {
					break
				}
				contiguousEndIdx = idx
				if next.StartTS < contiguousMinStart {
					contiguousMinStart = next.StartTS
				}
			}
			retryBudget := pageBudget
			if retryBudget <= 0 {
				retryBudget = 1
			}
			stats.recordRange(contiguousMinStart, cur.EndTS)
			retryRes, retryErr := fetcher.FetchLogWindow(ctx, adapters.LogWindowRequest{
				Since:          contiguousMinStart,
				Until:          cur.EndTS,
				PageSize:       settings.LogPageSize,
				StartPage:      cur.NextPage,
				MaxPages:       retryBudget,
				ForceZeroSince: true,
			})
			if retryRes != nil {
				stats.PagesFetched += retryRes.PagesFetched
				stats.EntriesFetched += len(retryRes.Entries)
				if len(retryRes.Entries) > 0 {
					ins, insErr := insertEntries(retryRes.Entries)
					stats.EntriesInserted += ins
					if insErr != nil {
						return stats, errors.Join(insErr, saveCursor())
					}
				}
				pageBudget -= retryRes.PagesFetched
			}
			tail := cursor.PendingSlices[contiguousEndIdx+1:]
			for i := range tail {
				tail[i].ForceZeroSince = true
			}
			if retryErr == nil && (retryRes == nil || !retryRes.HasMore) {
				cursor.PendingSlices = tail
				cursor.LastError = ""
				if err := saveCursor(); err != nil {
					return stats, err
				}
				continue
			}
			cur = model.LogSlice{
				StartTS:        contiguousMinStart,
				EndTS:          cur.EndTS,
				NextPage:       cur.NextPage,
				Partial:        cur.Partial,
				ForceZeroSince: true,
			}
			cursor.PendingSlices = append([]model.LogSlice{cur}, tail...)
			res = retryRes
			fetchErr = retryErr
		}

		if fetchErr != nil {
			if res != nil && res.PagesFetched > 0 {
				cur.EndTS = res.NextEndTS
				cur.NextPage = res.NextPage
				cur.Partial = true
				cursor.PendingSlices[0] = cur
			}
			var ne *netx.Error
			if errors.As(fetchErr, &ne) && ne.IsRateLimited() {
				cursor.Consecutive429++
				cd := compute429Cooldown(ne.RetryAfter, cursor.Consecutive429)
				cursor.CooldownUntil = time.Now().Unix() + int64(cd.Seconds())
				m.noteHostRateLimit(site.Domain, cd)
			}
			cursor.LastError = fetchErr.Error()
			return stats, errors.Join(fetchErr, saveCursor())
		}

		if res != nil && res.HasMore {
			if cur.NextPage == 1 && res.Total >= 2000 && res.MinTS > cur.StartTS && res.MinTS < cur.EndTS && cur.EndTS-cur.StartTS > 3600 {
				mid := cur.StartTS + (res.MinTS-cur.StartTS)/2
				split := []model.LogSlice{
					{StartTS: mid, EndTS: res.MinTS, NextPage: 1, Partial: true, ForceZeroSince: cur.ForceZeroSince},
					{StartTS: cur.StartTS, EndTS: mid + sliceBoundaryOverlap, NextPage: 1, ForceZeroSince: cur.ForceZeroSince},
				}
				cursor.PendingSlices = append(split, cursor.PendingSlices[1:]...)
				if err := saveCursor(); err != nil {
					return stats, err
				}
				continue
			}
			cur.EndTS = res.NextEndTS
			cur.NextPage = res.NextPage
			cur.Partial = true
			cursor.PendingSlices[0] = cur
			cursor.LastError = ""
			if err := saveCursor(); err != nil {
				return stats, err
			}
			break
		}

		// Slice completed cleanly.
		cursor.PendingSlices = cursor.PendingSlices[1:]
		cursor.LastError = ""
		if err := saveCursor(); err != nil {
			return stats, err
		}
	}

	if len(cursor.PendingSlices) == 0 {
		if cursor.HeadTS > cursor.WatermarkTS {
			cursor.WatermarkTS = cursor.HeadTS
		}
		cursor.BackfillDone = true
		cursor.CooldownUntil = 0
		cursor.Consecutive429 = 0
		cursor.LastError = ""
		if err := saveCursor(); err != nil {
			return stats, err
		}
		site.LastLogTS = cursor.WatermarkTS
		stats.PendingSlices = 0
		return stats, nil
	}

	stats.PendingSlices = len(cursor.PendingSlices)
	return stats, fmt.Errorf("日志分段同步尚未完成（剩余 %d 个时间窗），下次同步将自动续传", len(cursor.PendingSlices))
}

func compute429Cooldown(retryAfter time.Duration, consecutive int) time.Duration {
	if consecutive < 1 {
		consecutive = 1
	}
	shift := consecutive - 1
	if shift > 4 {
		shift = 4
	}
	backoff := 60 * time.Second * time.Duration(1<<shift)
	if retryAfter > backoff {
		backoff = retryAfter
	}
	if backoff > 30*time.Minute {
		backoff = 30 * time.Minute
	}
	return backoff
}

func (m *Manager) tagModels(prices []adapters.PriceEntry) []model.ModelPrice {
	re, err := regexp.Compile(m.Settings().ModelTagRegex)
	out := make([]model.ModelPrice, 0, len(prices))
	for _, p := range prices {
		base := p.ModelName
		tag := ""
		if err == nil {
			if match := re.FindStringSubmatch(p.ModelName); len(match) >= 3 {
				tag = strings.TrimSpace(match[1])
				base = strings.TrimSpace(match[2])
			}
		}
		out = append(out, model.ModelPrice{
			ModelName: p.ModelName, BaseName: base, Tag: tag, QuotaType: p.QuotaType,
			InputPrice: p.InputPrice, OutputPrice: p.OutputPrice, PerCallPrice: p.PerCallPrice,
			Ratio: p.Ratio, CompletionRatio: p.CompletionRatio, GroupRatio: p.GroupRatio,
			RawJSON: p.RawJSON,
		})
	}
	return out
}

// Enumerating sites is bounded by the store timeout even for a cancelled
// round, preserving the per-site cancellation results returned by this API.
func (m *Manager) SyncAll(ctx context.Context, opts SyncOptions) []SyncResult {
	sites, err := m.store.ListSites(context.WithoutCancel(ctx))
	if err != nil {
		return []SyncResult{{OK: false, Message: err.Error()}}
	}
	settings := m.Settings()
	limit := settings.SyncConcurrency
	if limit <= 0 || limit > 32 {
		limit = 4
	}
	results := make([]SyncResult, 0, len(sites))
	for _, site := range sites {
		if site.Status == "disabled" {
			continue
		}
		results = append(results, SyncResult{SiteID: site.ID})
	}
	limit = min(limit, len(results))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range limit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				id := results[i].SiteID
				if err := ctx.Err(); err != nil {
					results[i].Message = err.Error()
					continue
				}
				res, err := m.SyncSite(ctx, id, opts)
				if res == nil {
					res = &SyncResult{SiteID: id, OK: false, Message: errString(err)}
				}
				results[i] = *res
			}
		}()
	}
	for i := range results {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
}

func (m *Manager) SyncModels(ctx context.Context, id int64) (n int, retErr error) {
	lock := m.siteLock(id)
	if !lock.TryLock() {
		return 0, errors.New("该站点正在同步中")
	}
	defer lock.Unlock()
	runID, _ := m.store.StartSyncRun(ctx, "models", &id)
	defer func() { finishRun(ctx, m.store, runID, retErr) }()
	site, err := m.store.GetSite(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("读取站点 %d: %w", id, err)
	}
	if site == nil {
		return 0, errors.New("站点不存在")
	}
	adapter, err := m.buildAdapter(ctx, site, m.decryptSession(site))
	if err != nil {
		return 0, err
	}
	defer adapter.Close()
	if _, err := adapter.FetchOverview(ctx); err != nil {
		adapter.Close()
		password := m.decryptPassword(site)
		if password == "" {
			return 0, err
		}
		adapter, _, err = m.loginWithPassword(ctx, site, password)
		if err != nil {
			return 0, err
		}
		defer adapter.Close()
	}
	prices, err := adapter.FetchModels(ctx)
	if err != nil {
		return 0, err
	}
	models := m.tagModels(prices)
	if err := m.store.ReplaceModels(ctx, site.ID, models); err != nil {
		return 0, err
	}
	m.persistSession(ctx, site, adapter)
	return len(models), nil
}

func (m *Manager) SyncAllModels(ctx context.Context) []SyncResult {
	sites, err := m.store.ListSites(ctx)
	if err != nil {
		return []SyncResult{{OK: false, Message: err.Error()}}
	}
	results := make([]SyncResult, 0, len(sites))
	for _, site := range sites {
		if site.Status == "disabled" {
			continue
		}
		var n int
		var err error
		for attempt := 0; attempt < 4; attempt++ {
			n, err = m.SyncModels(ctx, site.ID)
			if err == nil || !strings.Contains(err.Error(), "正在同步中") {
				break
			}
			select {
			case <-time.After(10 * time.Second):
			case <-ctx.Done():
				err = ctx.Err()
				attempt = 4
			}
		}
		results = append(results, SyncResult{
			SiteID: site.ID, OK: err == nil, Message: errString(err), ModelsUpdated: n,
		})
	}
	return results
}

func (m *Manager) CheckinSite(ctx context.Context, id int64) (res *adapters.CheckinResult, retErr error) {
	lock := m.siteLock(id)
	if !lock.TryLock() {
		return nil, errors.New("该站点正在同步中")
	}
	defer lock.Unlock()
	runID, _ := m.store.StartSyncRun(ctx, "checkin", &id)
	defer func() { finishRun(ctx, m.store, runID, retErr) }()
	site, err := m.store.GetSite(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("读取站点 %d: %w", id, err)
	}
	if site == nil {
		return nil, errors.New("站点不存在")
	}
	adapter, err := m.buildAdapter(ctx, site, m.decryptSession(site))
	if err != nil {
		return nil, err
	}
	defer adapter.Close()
	if _, err := adapter.FetchOverview(ctx); err != nil {
		if password := m.decryptPassword(site); password != "" {
			adapter.Close()
			adapter, _, err = m.loginWithPassword(ctx, site, password)
			if err != nil {
				return nil, err
			}
			defer adapter.Close()
		} else {
			return nil, err
		}
	}
	res, err = adapter.DoCheckin(ctx)
	if err != nil {
		return nil, err
	}
	if res != nil && res.Success {
		_ = m.store.UpdateSiteSyncState(ctx, site.ID, "active", "", true, true, time.Now().Format("2006-01-02"))
	}
	m.persistSession(ctx, site, adapter)
	return res, nil
}

func finishRun(ctx context.Context, st store.Store, runID int64, err error) {
	if runID <= 0 {
		return
	}
	status := "success"
	message := ""
	if err != nil {
		status = "error"
		message = err.Error()
	}
	_ = st.FinishSyncRun(ctx, runID, status, message)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func (m *Manager) GetSite(ctx context.Context, id int64) (*model.Site, error) {
	return m.store.GetSite(ctx, id)
}

func (m *Manager) Store() store.Store       { return m.store }
func (m *Manager) Keyring() *secure.Keyring { return m.keyring }

type syncRunKey struct{}
type loginMetaKey struct{}
type loginMeta struct {
	ready                 bool
	adapter, name, avatar string
	quota                 float64
}

func (m *Manager) saveLoginMeta(ctx context.Context, id int64, adapter, name, avatar string, quota float64) {
	if meta, ok := ctx.Value(loginMetaKey{}).(*loginMeta); ok {
		*meta = loginMeta{true, adapter, name, avatar, quota}
		return
	}
	_ = m.store.UpdateSiteAfterLogin(ctx, id, adapter, name, avatar, quota)
}

// Store is the backend-neutral persistence contract used by this service.
type Store = store.Store

// New constructs the service without I/O. NewManager additionally loads the
// application's encrypted settings, keyring and local rules at startup.
func New(st Store) *Manager {
	m := &Manager{store: st, settings: model.DefaultSettings(), rules: adapters.EmptyRuleBook(),
		siteLocks: map[int64]*sync.Mutex{}, clients: map[int64]*pooledClient{}, hostGates: map[string]*hostGate{},
		modelSquareSettingsChanged: make(chan struct{}, 1)}
	m.notifications = newNotificationService(m)
	return m
}
