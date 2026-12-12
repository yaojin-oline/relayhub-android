package mobile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	"relayhub/internal/service"
	"relayhub/internal/store"
	_ "relayhub/internal/store/sqlite"
)

// Engine runs the RelayHub Go backend directly in-process inside Android via JNI (gomobile).
// Zero HTTP server, zero TCP loopback socket, zero child process overhead.
type Engine struct {
	mu      sync.RWMutex
	st      store.Store
	mgr     *service.Manager
	dataDir string
	cancel  context.CancelFunc
}

func NewEngine(dataDir string) (*Engine, error) {
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absData, 0o755); err != nil {
		return nil, err
	}

	st, err := store.Open(context.Background(), store.Options{Path: filepath.Join(absData, "relayhub.db")})
	if err != nil {
		return nil, err
	}

	keyring, err := secure.LoadKeyring(filepath.Join(absData, "secret.key"))
	if err != nil {
		_ = st.Close()
		return nil, err
	}

	rulesPath := filepath.Join(absData, "domain_rules.json")
	if _, err := os.Stat(rulesPath); os.IsNotExist(err) {
		_ = os.WriteFile(rulesPath, []byte(adapters.DefaultRulesJSON()), 0o644)
	}

	mgr, err := service.NewManager(context.Background(), st, keyring, absData)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	mgr.MigratePlaintextTokens(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	mgr.StartScheduler(ctx)

	return &Engine{
		st:      st,
		mgr:     mgr,
		dataDir: absData,
		cancel:  cancel,
	}, nil
}

func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
	if e.mgr != nil {
		e.mgr.Close()
		e.mgr = nil
	}
	if e.st != nil {
		_ = e.st.Close()
		e.st = nil
	}
}

func mustJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (e *Engine) publicSettings() model.Settings {
	live := e.mgr.Settings()
	live.RedactNotificationSecrets()
	live.ModelSquareIntervalMinutes = live.ModelSquareInterval()
	live.CaptchaAPIKeyEnc = ""
	live.CaptchaAPIKey = ""
	live.CaptchaAPIKeyConfigured = e.mgr.Settings().CaptchaAPIKey != ""
	live.ProxySubContent = ""
	live.ProxyPool = nil
	return live
}

func (e *Engine) Meta() (string, error) {
	counts, _ := e.mgr.Store().DebugCounts(context.Background())
	return mustJSON(map[string]any{
		"version":   "1.2.0-native-jni",
		"data_dir":  e.dataDir,
		"db_counts": counts,
		"settings":  e.publicSettings(),
	})
}

func (e *Engine) Dashboard(days int, top int) (string, error) {
	if days <= 0 {
		days = 14
	}
	if top <= 0 {
		top = 10
	}
	data, err := e.mgr.Dashboard(context.Background(), days, top)
	if err != nil {
		return "", err
	}
	return mustJSON(data)
}

func (e *Engine) ListSites() (string, error) {
	views, err := e.mgr.ListSiteViews(context.Background())
	if err != nil {
		return "", err
	}
	if views == nil {
		views = []service.SiteView{}
	}
	return mustJSON(views)
}

func (e *Engine) AddSite(inputJSON string) (string, error) {
	var input service.SiteInput
	if err := json.Unmarshal([]byte(inputJSON), &input); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), e.mgr.LoginPrimeBudget())
	defer cancel()
	view, warning, err := e.mgr.AddSite(ctx, input)
	if err != nil {
		return "", err
	}
	return mustJSON(map[string]any{"site": view, "warning": warning})
}

func (e *Engine) BulkAddSites(reqJSON string) (string, error) {
	var req struct {
		Sites       []service.SiteInput `json:"sites"`
		Concurrency int                 `json:"concurrency"`
	}
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	if len(req.Sites) == 0 {
		return "", errors.New("sites 不能为空")
	}
	if len(req.Sites) > 200 {
		return "", errors.New("单次最多导入 200 个站点")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	results := e.mgr.AddSites(ctx, req.Sites, req.Concurrency)
	created, failed, warned := 0, 0, 0
	for _, item := range results {
		switch {
		case !item.OK:
			failed++
		case item.Warning != "":
			warned++
			created++
		default:
			created++
		}
	}
	return mustJSON(map[string]any{
		"results": results, "created": created, "failed": failed, "warned": warned,
	})
}

func (e *Engine) UpdateSite(id int64, inputJSON string) (string, error) {
	var input service.SiteInput
	if err := json.Unmarshal([]byte(inputJSON), &input); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), e.mgr.LoginPrimeBudget())
	defer cancel()
	view, err := e.mgr.UpdateSite(ctx, id, input)
	if err != nil {
		return "", err
	}
	return mustJSON(view)
}

func (e *Engine) DeleteSite(id int64) error {
	return e.mgr.DeleteSite(context.Background(), id)
}

func (e *Engine) LoginSite(id int64) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), e.mgr.LoginPrimeBudget())
	defer cancel()
	if err := e.mgr.LoginAndPrime(ctx, id); err != nil {
		return "", err
	}
	view, _ := e.mgr.GetSiteView(context.Background(), id)
	return mustJSON(view)
}

func (e *Engine) SyncSite(id int64) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	res, err := e.mgr.SyncSite(ctx, id, service.SyncOptions{Manual: true})
	if err != nil {
		return "", err
	}
	return mustJSON(res)
}

func (e *Engine) CheckinSite(id int64) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := e.mgr.CheckinSite(ctx, id)
	if err != nil {
		return "", err
	}
	return mustJSON(res)
}

func (e *Engine) SyncModels(id int64) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	n, err := e.mgr.SyncModels(ctx, id)
	if err != nil {
		return "", err
	}
	return mustJSON(map[string]int{"models": n})
}

func (e *Engine) SyncAll() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	results := e.mgr.SyncAll(ctx, service.SyncOptions{Manual: true})
	return mustJSON(results)
}

func (e *Engine) CheckinAll() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	sites, err := e.mgr.Store().ListSites(ctx)
	if err != nil {
		return "", err
	}
	out := []map[string]any{}
	for _, site := range sites {
		if !site.CheckinEnabled || site.CheckedInToday || site.Status == "disabled" {
			continue
		}
		res, err := e.mgr.CheckinSite(ctx, site.ID)
		item := map[string]any{"site_id": site.ID, "site_name": site.Name}
		if err != nil {
			item["ok"] = false
			item["message"] = err.Error()
		} else if res == nil {
			item["ok"] = false
			item["message"] = "签到接口未返回结果"
		} else {
			item["ok"] = res.Success
			item["message"] = res.Message
			item["quota"] = res.Quota
		}
		out = append(out, item)
	}
	return mustJSON(out)
}

func (e *Engine) PasswordChange(reqJSON string) (string, error) {
	var req struct {
		SiteIDs []int64 `json:"site_ids"`
		DryRun  bool    `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	results, err := e.mgr.ChangePasswords(ctx, req.SiteIDs, req.DryRun)
	if err != nil {
		return "", err
	}
	return mustJSON(results)
}

func (e *Engine) Models(q string, tag string, siteID int64, sortBy string, priced bool) (string, error) {
	data, err := e.mgr.ModelPlaza(context.Background(), q, tag, siteID, sortBy, priced)
	if err != nil {
		return "", err
	}
	return mustJSON(data)
}

func (e *Engine) Logs(siteID int64, modelName string, from string, to string, page int, size int) (string, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 30
	}
	rows, total, err := e.mgr.Logs(context.Background(), model.LogFilter{
		SiteID: siteID,
		Model:  modelName,
		From:   from,
		To:     to,
		Page:   page,
		Size:   size,
	})
	if err != nil {
		return "", err
	}
	if rows == nil {
		rows = []model.LogEntry{}
	}
	for i := range rows {
		rows[i].SiteAvatar = service.AvatarURL(rows[i].SiteID, rows[i].SiteAvatar)
	}
	return mustJSON(map[string]any{
		"items": rows, "total": total, "page": page, "size": size,
	})
}

func (e *Engine) LogModels() (string, error) {
	models, err := e.mgr.Store().DistinctLogModels(context.Background())
	if err != nil {
		return "", err
	}
	if models == nil {
		models = []string{}
	}
	return mustJSON(models)
}

func (e *Engine) Analysis() (string, error) {
	data, err := e.mgr.Analysis(context.Background())
	if err != nil {
		return "", err
	}
	return mustJSON(data)
}

func (e *Engine) GetSettings() (string, error) {
	return mustJSON(e.publicSettings())
}

func (e *Engine) SaveSettings(settingsJSON string) (string, error) {
	var input struct {
		model.Settings
		CaptchaAPIKey      string `json:"captcha_api_key"`
		ClearCaptchaAPIKey bool   `json:"clear_captcha_api_key"`
	}
	input.Settings = e.mgr.Settings()
	if err := json.Unmarshal([]byte(settingsJSON), &input); err != nil {
		return "", err
	}
	settings := input.Settings
	settings.NormalizeNotifications()
	settings.CaptchaProvider = strings.ToLower(strings.TrimSpace(settings.CaptchaProvider))
	settings.CaptchaBaseURL = strings.TrimSpace(settings.CaptchaBaseURL)
	settings.Proxy = strings.TrimSpace(settings.Proxy)
	settings.ProxySubscription = strings.TrimSpace(settings.ProxySubscription)
	settings.ProxyNodes = strings.TrimSpace(settings.ProxyNodes)
	if settings.Proxy != "" {
		if _, ok := netx.NormalizeProxy(settings.Proxy); !ok {
			return "", errors.New("代理地址格式不正确")
		}
	}
	if settings.ModelTagRegex != "" {
		if _, err := regexp.Compile(settings.ModelTagRegex); err != nil {
			return "", errors.New("模型标签正则无效: " + err.Error())
		}
	}
	if err := e.mgr.SaveSettingsWithSecret(context.Background(), settings, strings.TrimSpace(input.CaptchaAPIKey), input.ClearCaptchaAPIKey); err != nil {
		return "", err
	}
	return mustJSON(e.publicSettings())
}

func (e *Engine) RefreshProxy() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	usable, unsupported, err := e.mgr.RefreshProxyPool(ctx)
	resp := map[string]any{"usable": usable, "unsupported": unsupported}
	if err != nil {
		resp["error"] = err.Error()
	}
	return mustJSON(resp)
}

func (e *Engine) GetRules() (string, error) {
	p := filepath.Join(e.dataDir, "domain_rules.json")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			b = []byte(adapters.DefaultRulesJSON())
			_ = os.WriteFile(p, b, 0o644)
		} else {
			return "", err
		}
	}
	return mustJSON(map[string]string{"json": string(b)})
}

func (e *Engine) SaveRules(rulesJSON string) error {
	return e.mgr.SaveRules([]byte(rulesJSON))
}

func (e *Engine) SyncRuns(limit int) (string, error) {
	if limit <= 0 {
		limit = 30
	}
	runs, err := e.mgr.Store().ListSyncRuns(context.Background(), limit)
	if err != nil {
		return "", err
	}
	if runs == nil {
		runs = []model.SyncRun{}
	}
	return mustJSON(runs)
}

func (e *Engine) NotifyBindings() (string, error) {
	b, err := e.mgr.Store().NotifyBindings(context.Background(), service.NotifyOwnerID)
	if err != nil {
		return "", err
	}
	if b == nil {
		b = []model.NotifyBinding{}
	}
	return mustJSON(b)
}

func (e *Engine) ExportData() (string, error) {
	sites, err := e.mgr.Store().BackupSites(context.Background())
	if err != nil {
		return "", err
	}
	daily, _ := e.mgr.Store().AllDailyTotals(context.Background())
	models, _ := e.mgr.Store().ListModels(context.Background())
	rulesRaw, _ := os.ReadFile(filepath.Join(e.dataDir, "domain_rules.json"))
	return mustJSON(map[string]any{
		"exported_at": store.NowISO(),
		"sites":       sites,
		"daily":       daily,
		"models":      models,
		"settings":    e.publicSettings(),
		"rules":       string(rulesRaw),
	})
}

// GetAvatarBytes returns decoded raw image bytes for a site avatar directly over JNI.
func (e *Engine) GetAvatarBytes(siteID int64) ([]byte, error) {
	site, err := e.mgr.Store().GetSite(context.Background(), siteID)
	if err != nil || site == nil || site.Avatar == "" {
		return nil, nil
	}
	raw := site.Avatar
	if !strings.HasPrefix(raw, "data:") {
		return nil, nil
	}
	comma := strings.Index(raw, ",")
	if comma < 0 {
		return nil, nil
	}
	meta := strings.TrimPrefix(raw[:comma], "data:")
	payload := raw[comma+1:]
	if strings.Contains(meta, "base64") {
		return base64.StdEncoding.DecodeString(payload)
	}
	return []byte(payload), nil
}
