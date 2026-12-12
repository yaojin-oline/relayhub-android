package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"relayhub/internal/adapters"
	"relayhub/internal/model"
	"relayhub/internal/netx"
	"relayhub/internal/service"
	"relayhub/internal/store"
	"relayhub/internal/telemetry"
)

type Server struct {
	mgr       *service.Manager
	dataDir   string
	handler   http.Handler
	telemetry *telemetry.Reporter
	version   string

	updateMu   sync.Mutex
	updateAt   time.Time
	updateBody []byte
}

type envelope struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

func New(mgr *service.Manager, dataDir string) *Server {
	s := &Server{mgr: mgr, dataDir: dataDir}
	mux := http.NewServeMux()
	s.routes(mux)
	s.handler = s.withCommon(mux)
	return s
}

func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) SetTelemetry(r *telemetry.Reporter) { s.telemetry = r }

// SetVersion 由 main 注入构建期版本号（go build -ldflags "-X main.Version=x.y.z"）。
func (s *Server) SetVersion(v string) { s.version = v }

func (s *Server) metaVersion() string {
	if s.version == "" {
		return "dev"
	}
	return s.version
}

func (s *Server) withCommon(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data: https:; style-src 'self' 'unsafe-inline'; "+
				"script-src 'self' 'unsafe-inline'; connect-src 'self'; font-src 'self' data:; frame-ancestors 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			// Dashboard payloads are a few hundred KB of JSON; compressing on the
			// fly is worth far more than the few CPU cycles it costs.
			if acceptsGzip(r) && !strings.HasPrefix(r.URL.Path, "/api/avatar/") {
				gzw := &gzipResponseWriter{ResponseWriter: w}
				gzw.start()
				defer gzw.finish()
				w = gzw
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && r.URL.Path != "/api/tools/cfsolve/download" {
				if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
					writeError(w, http.StatusUnsupportedMediaType, "Content-Type 必须为 application/json")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/meta", s.handleMeta)
	mux.HandleFunc("GET /api/update/latest", s.handleUpdateLatest)
	mux.HandleFunc("GET /api/tools/cfsolve", StatusHandler)
	mux.HandleFunc("POST /api/tools/cfsolve/download", DownloadHandler)

	mux.HandleFunc("GET /api/sites", s.handleListSites)
	mux.HandleFunc("POST /api/sites", s.handleAddSite)
	mux.HandleFunc("POST /api/sites/bulk", s.handleBulkAddSites)
	mux.HandleFunc("GET /api/sites/{id}", s.handleGetSite)
	mux.HandleFunc("PUT /api/sites/{id}", s.handleUpdateSite)
	mux.HandleFunc("DELETE /api/sites/{id}", s.handleDeleteSite)
	mux.HandleFunc("POST /api/sites/{id}/login", s.handleLoginSite)
	mux.HandleFunc("POST /api/sites/{id}/sync", s.handleSyncSite)
	mux.HandleFunc("POST /api/sites/{id}/checkin", s.handleCheckinSite)
	mux.HandleFunc("POST /api/sites/{id}/models", s.handleSyncModels)
	mux.HandleFunc("POST /api/sites/sync-all", s.handleSyncAll)
	mux.HandleFunc("POST /api/sites/checkin-all", s.handleCheckinAll)
	mux.HandleFunc("POST /api/sites/password-change", s.handlePasswordChange)

	mux.HandleFunc("GET /api/dashboard", s.handleDashboard)
	mux.HandleFunc("GET /api/models", s.handleModels)
	mux.HandleFunc("GET /api/plaza/pricing", s.handlePlazaPricing)
	mux.HandleFunc("GET /api/perf-metrics/summary", s.handlePerfMetricsSummary)
	mux.HandleFunc("GET /api/perf-metrics", s.handlePerfMetrics)
	mux.HandleFunc("GET /api/logs", s.handleLogs)
	mux.HandleFunc("GET /api/logs/models", s.handleLogModels)
	mux.HandleFunc("GET /api/avatar/{id}", s.handleAvatar)
	mux.HandleFunc("GET /api/analysis", s.handleAnalysis)

	s.notificationRoutes(mux)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("GET /api/telemetry/status", s.handleTelemetryStatus)
	mux.HandleFunc("POST /api/telemetry/toggle", s.handleTelemetryToggle)
	mux.HandleFunc("POST /api/telemetry/reset-id", s.handleTelemetryReset)
	mux.HandleFunc("PUT /api/settings", s.handleSaveSettings)
	mux.HandleFunc("GET /api/proxy/nodes", s.handleProxyNodes)
	mux.HandleFunc("POST /api/proxy/refresh", s.handleProxyRefresh)
	mux.HandleFunc("GET /api/rules", s.handleGetRules)
	mux.HandleFunc("PUT /api/rules", s.handleSaveRules)
	mux.HandleFunc("GET /api/sync-runs", s.handleSyncRuns)
	mux.HandleFunc("GET /api/export", s.handleExport)

	staticFS, err := fs.Sub(web.FS, "static")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/static/", http.StripPrefix("/static/", newAssetCache(staticFS)))

	if plazaFS, err := fs.Sub(web.FS, "plaza-dist"); err == nil {
		plazaAssets := newAssetCache(plazaFS)
		mux.Handle("/plaza/", http.StripPrefix("/plaza/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
			if clean != "" && clean != "." {
				if info, statErr := fs.Stat(plazaFS, clean); statErr == nil && !info.IsDir() {
					plazaAssets.ServeHTTP(w, r)
					return
				}
			}
			index, readErr := fs.ReadFile(plazaFS, "index.html")
			if readErr != nil {
				http.Error(w, "plaza UI not built", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(index)
		})))
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "接口不存在")
			return
		}
		index, err := fs.ReadFile(staticFS, "index.html")
		if err != nil {
			http.Error(w, "web UI not built", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}

func cacheControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeOK(w, map[string]any{"status": "ok", "time": store.NowISO()})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	counts, err := s.mgr.Store().DebugCounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, map[string]any{
		"version":   s.metaVersion(),
		"data_dir":  s.dataDir,
		"db_counts": counts,
		"settings":  s.publicSettings(),
	})
}

// handleUpdateLatest 代理 GitHub Release API：国内直连 api.github.com 会被污染或限流，这里带 5 分钟缓存。
// 返回体与 GitHub 同构（tag_name / name / html_url / body / published_at），前端无需改动。
func (s *Server) handleUpdateLatest(w http.ResponseWriter, r *http.Request) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if len(s.updateBody) > 0 && time.Since(s.updateAt) < 5*time.Minute {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(s.updateBody)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/yaojin-oline/relayhub/releases/latest", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "RelayHub/"+s.metaVersion())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "无法连接 GitHub："+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, "GitHub 返回 "+resp.Status)
		return
	}
	var out struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		HTMLURL     string `json:"html_url"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	body, _ := json.Marshal(out)
	s.updateBody = body
	s.updateAt = time.Now()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(body)
}

func (s *Server) handleListSites(w http.ResponseWriter, r *http.Request) {
	views, err := s.mgr.ListSiteViews(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if views == nil {
		views = []service.SiteView{}
	}
	writeOK(w, views)
}

func (s *Server) handleGetSite(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.mgr.GetSiteView(r.Context(), id)
	if err != nil || view == nil {
		writeError(w, http.StatusNotFound, "站点不存在")
		return
	}
	writeOK(w, view)
}

func (s *Server) handleAddSite(w http.ResponseWriter, r *http.Request) {
	var input service.SiteInput
	if err := decodeBody(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), s.mgr.LoginPrimeBudget())
	defer cancel()
	view, warning, err := s.mgr.AddSite(ctx, input)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, map[string]any{"site": view, "warning": warning})
}

func (s *Server) handleBulkAddSites(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sites       []service.SiteInput `json:"sites"`
		Concurrency int                 `json:"concurrency"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Sites) == 0 {
		writeError(w, http.StatusBadRequest, "sites 不能为空")
		return
	}
	if len(req.Sites) > 200 {
		writeError(w, http.StatusBadRequest, "单次最多导入 200 个站点")
		return
	}
	// Each site performs a full login + prime; allow a generous budget and detach
	// from transient client/navigation cancellation once accepted.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Minute)
	defer cancel()
	results := s.mgr.AddSites(ctx, req.Sites, req.Concurrency)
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
	writeOK(w, map[string]any{
		"results": results, "created": created, "failed": failed, "warned": warned,
	})
}

func (s *Server) handleUpdateSite(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var input service.SiteInput
	if err := decodeBody(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), s.mgr.LoginPrimeBudget())
	defer cancel()
	view, err := s.mgr.UpdateSite(ctx, id, input)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, view)
}

func (s *Server) handleDeleteSite(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.mgr.DeleteSite(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, map[string]any{"deleted": id})
}

func (s *Server) handleLoginSite(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), s.mgr.LoginPrimeBudget())
	defer cancel()
	if err := s.mgr.LoginAndPrime(ctx, id); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	view, err := s.mgr.GetSiteView(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, view)
}

func (s *Server) handleSyncSite(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 180*time.Second)
	defer cancel()
	result, err := s.mgr.SyncSite(ctx, id, service.SyncOptions{Manual: true})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, result)
}

func (s *Server) handleCheckinSite(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	result, err := s.mgr.CheckinSite(ctx, id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, result)
}

func (s *Server) handleSyncModels(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	n, err := s.mgr.SyncModels(ctx, id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"models": n})
}

func (s *Server) handleSyncAll(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Minute)
	defer cancel()
	results := s.mgr.SyncAll(ctx, service.SyncOptions{Manual: true})
	writeOK(w, results)
}

func (s *Server) handleCheckinAll(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	sites, err := s.mgr.Store().ListSites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := []map[string]any{}
	for _, site := range sites {
		if !site.CheckinEnabled || site.CheckedInToday || site.Status == "disabled" {
			continue
		}
		res, err := s.mgr.CheckinSite(ctx, site.ID)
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
	writeOK(w, out)
}

func (s *Server) handlePasswordChange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SiteIDs []int64 `json:"site_ids"`
		DryRun  bool    `json:"dry_run"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	results, err := s.mgr.ChangePasswords(ctx, req.SiteIDs, req.DryRun)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, results)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	days := intQuery(r, "days", 14)
	top := intQuery(r, "top", 10)
	data, err := s.mgr.Dashboard(r.Context(), days, top)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, data)
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	tag := r.URL.Query().Get("tag")
	sortBy := r.URL.Query().Get("sort")
	siteID, _ := strconv.ParseInt(r.URL.Query().Get("site_id"), 10, 64)
	priced := r.URL.Query().Get("priced") == "1"
	data, err := s.mgr.ModelPlaza(r.Context(), q, tag, siteID, sortBy, priced)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, data)
}

func (s *Server) handlePlazaPricing(w http.ResponseWriter, r *http.Request) {
	data, err := s.mgr.PlazaPricing(r.Context())
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(data)
}

func (s *Server) handlePerfMetricsSummary(w http.ResponseWriter, r *http.Request) {
	hours := intQuery(r, "hours", 24)
	recentModels := r.URL.Query()["recent_model"]
	siteFilter := r.URL.Query().Get("site")
	data, err := s.mgr.PlazaPerfSummary(r.Context(), hours, recentModels, siteFilter)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (s *Server) handlePerfMetrics(w http.ResponseWriter, r *http.Request) {
	modelName := strings.TrimSpace(r.URL.Query().Get("model"))
	if modelName == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "model is required"})
		return
	}
	hours := intQuery(r, "hours", 24)
	siteFilter := r.URL.Query().Get("site")
	data, err := s.mgr.PlazaPerfDetail(r.Context(), modelName, hours, siteFilter)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	filter := model.LogFilter{
		SiteID: int64(intQuery(r, "site_id", 0)),
		Model:  r.URL.Query().Get("model"),
		From:   r.URL.Query().Get("from"),
		To:     r.URL.Query().Get("to"),
		Page:   intQuery(r, "page", 1),
		Size:   intQuery(r, "size", 50),
	}
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.Size < 1 || filter.Size > 200 {
		filter.Size = 50
	}
	rows, total, err := s.mgr.Logs(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == nil {
		rows = []model.LogEntry{}
	}
	// Each row carries the site icon; serve it as a cacheable URL instead of
	// repeating ~96 KB of base64 per log line (50 rows used to weigh 4.9 MB).
	for i := range rows {
		rows[i].SiteAvatar = service.AvatarURL(rows[i].SiteID, rows[i].SiteAvatar)
	}
	writeOK(w, map[string]any{
		"items": rows, "total": total, "page": filter.Page, "size": filter.Size,
	})
}

func (s *Server) handleLogModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.mgr.Store().DistinctLogModels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if models == nil {
		models = []string{}
	}
	writeOK(w, models)
}

func (s *Server) handleAnalysis(w http.ResponseWriter, r *http.Request) {
	data, err := s.mgr.Analysis(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, data)
}

func (s *Server) publicSettings() model.Settings {
	live := s.mgr.Settings()
	live.RedactNotificationSecrets()
	live.ModelSquareIntervalMinutes = live.ModelSquareInterval()
	live.CaptchaAPIKeyEnc = ""
	live.CaptchaAPIKey = ""
	live.CaptchaAPIKeyConfigured = s.mgr.Settings().CaptchaAPIKey != ""
	// The cached subscription payload and the resolved pool contain proxy
	// credentials, so they never leave the server.
	live.ProxySubContent = ""
	live.ProxyPool = nil
	return live
}

func (s *Server) handleTelemetryStatus(w http.ResponseWriter, r *http.Request) {
	if s.telemetry == nil {
		writeError(w, http.StatusServiceUnavailable, "telemetry unavailable")
		return
	}
	writeOK(w, s.telemetry.Status())
}
func (s *Server) handleTelemetryToggle(w http.ResponseWriter, r *http.Request) {
	if s.telemetry == nil {
		writeError(w, http.StatusServiceUnavailable, "telemetry unavailable")
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeBody(r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	settings := s.mgr.Settings()
	settings.TelemetryEnabled = in.Enabled
	if err := s.mgr.SaveSettings(r.Context(), settings); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.telemetry.SetEnabled(in.Enabled)
	writeOK(w, s.telemetry.Status())
}
func (s *Server) handleTelemetryReset(w http.ResponseWriter, r *http.Request) {
	if s.telemetry == nil {
		writeError(w, http.StatusServiceUnavailable, "telemetry unavailable")
		return
	}
	if err := s.telemetry.ResetID(); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeOK(w, s.telemetry.Status())
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeOK(w, s.publicSettings())
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		model.Settings
		CaptchaAPIKey      string `json:"captcha_api_key"`
		ClearCaptchaAPIKey bool   `json:"clear_captcha_api_key"`
	}
	input.Settings = s.mgr.Settings()
	if err := decodeBody(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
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
			writeError(w, http.StatusBadRequest, "代理地址格式不正确：支持 http:// / https:// / socks5:// / socks4://，例如 socks5://127.0.0.1:1080 或 http://user:pass@host:port")
			return
		}
	}
	if settings.ProxySubscription != "" &&
		!strings.HasPrefix(strings.ToLower(settings.ProxySubscription), "http://") &&
		!strings.HasPrefix(strings.ToLower(settings.ProxySubscription), "https://") {
		settings.ProxySubscription = "https://" + settings.ProxySubscription
	}
	previous := s.mgr.Settings()
	switch settings.CaptchaProvider {
	case "", "2captcha", "capsolver":
	default:
		writeError(w, http.StatusBadRequest, "验证码服务仅支持 2captcha 或 capsolver")
		return
	}
	if settings.ModelTagRegex != "" {
		if _, err := regexp.Compile(settings.ModelTagRegex); err != nil {
			writeError(w, http.StatusBadRequest, "模型标签正则无效: "+err.Error())
			return
		}
	}
	if settings.SyncConcurrency <= 0 || settings.SyncConcurrency > 32 {
		settings.SyncConcurrency = 4
	}
	if settings.RequestTimeout <= 0 || settings.RequestTimeout > 300 {
		settings.RequestTimeout = 30
	}
	if settings.CaptchaTimeout < 30 || settings.CaptchaTimeout > 600 {
		settings.CaptchaTimeout = 120
	}
	if settings.ProfileThreshold <= 0 {
		settings.ProfileThreshold = model.DefaultProfileThreshold
	}
	if settings.ProfileMinSamples <= 0 {
		settings.ProfileMinSamples = 3
	}
	if settings.SyncIntervalMinutes <= 0 {
		settings.SyncIntervalMinutes = 5
	}
	settings.ModelSquareIntervalMinutes = settings.ModelSquareInterval()
	if settings.ModelSyncHour < 0 || settings.ModelSyncHour > 23 {
		settings.ModelSyncHour = 1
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
	if err := s.mgr.SaveSettingsWithSecret(r.Context(), settings, strings.TrimSpace(input.CaptchaAPIKey), input.ClearCaptchaAPIKey); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.telemetry != nil {
		s.telemetry.SetEndpoint(settings.TelemetryEndpoint)
	}
	// A new or changed subscription is fetched right away so the per-site proxy
	// switch has nodes to point at without an extra manual refresh.
	subChanged := strings.TrimSpace(previous.ProxySubscription) != strings.TrimSpace(settings.ProxySubscription)
	needsFetch := strings.TrimSpace(settings.ProxySubscription) != "" &&
		(subChanged || strings.TrimSpace(previous.ProxySubContent) == "")
	var refresh map[string]any
	if needsFetch {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 45*time.Second)
		usable, unsupported, subErr := s.mgr.RefreshProxyPool(ctx)
		cancel()
		refresh = map[string]any{"usable": usable, "unsupported": unsupported}
		if subErr != nil {
			refresh["error"] = subErr.Error()
		}
	}
	body := struct {
		model.Settings
		ProxyRefresh map[string]any `json:"proxy_refresh,omitempty"`
	}{Settings: s.publicSettings(), ProxyRefresh: refresh}
	writeOK(w, body)
}

func (s *Server) handleProxyNodes(w http.ResponseWriter, r *http.Request) {
	entries := s.mgr.ProxyEntries()
	out := make([]map[string]any, 0, len(entries))
	usable := 0
	for _, entry := range entries {
		if entry.Usable {
			usable++
		}
		out = append(out, map[string]any{
			"scheme":   entry.Scheme,
			"name":     entry.Name,
			"usable":   entry.Usable,
			"reason":   entry.Reason,
			"endpoint": maskProxyEndpoint(entry.Raw),
		})
	}
	writeOK(w, map[string]any{"entries": out, "usable": usable, "total": len(entries)})
}

func (s *Server) handleProxyRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 45*time.Second)
	defer cancel()
	usable, unsupported, err := s.mgr.RefreshProxyPool(ctx)
	resp := map[string]any{"usable": usable, "unsupported": unsupported}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, resp)
}

// maskProxyEndpoint hides proxy credentials before they reach the browser.
func maskProxyEndpoint(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	host := u.Host
	if u.User != nil {
		host = u.User.Username() + "@" + u.Host
	}
	return u.Scheme + "://" + host
}

func (s *Server) handleGetRules(w http.ResponseWriter, r *http.Request) {
	path := filepath.Join(s.dataDir, "domain_rules.json")
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			_ = os.WriteFile(path, []byte(adapters.DefaultRulesJSON()), 0o644)
			b = []byte(adapters.DefaultRulesJSON())
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeOK(w, map[string]any{"json": string(b)})
}

func (s *Server) handleSaveRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JSON string `json:"json"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := adapters.ParseRules([]byte(req.JSON)); err != nil {
		writeError(w, http.StatusBadRequest, "规则无效: "+err.Error())
		return
	}
	if err := s.mgr.SaveRules([]byte(req.JSON)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, map[string]any{"saved": true})
}

func (s *Server) handleSyncRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.mgr.Store().ListSyncRuns(r.Context(), intQuery(r, "limit", 50))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if runs == nil {
		runs = []model.SyncRun{}
	}
	writeOK(w, runs)
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	sites, err := s.mgr.Store().BackupSites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	daily, err := s.mgr.Store().AllDailyTotals(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	models, err := s.mgr.Store().ListModels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rulesRaw, err := os.ReadFile(filepath.Join(s.dataDir, "domain_rules.json"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, map[string]any{
		"exported_at": store.NowISO(),
		"sites":       sites,
		"daily":       daily,
		"models":      models,
		"settings":    s.publicSettings(),
		"rules":       string(rulesRaw),
	})
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("无效的站点 ID")
	}
	return id, nil
}

func intQuery(r *http.Request, key string, fallback int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}

func decodeBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	const maxBodySize = 2 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize+1))
	if err != nil {
		return err
	}
	if len(body) > maxBodySize {
		return errors.New("请求体不能超过 2 MiB")
	}
	if len(body) == 0 {
		return errors.New("请求体为空")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("请求体必须只包含一个 JSON 值")
	}
	return nil
}

func writeOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(envelope{OK: true, Data: data})
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(envelope{OK: false, Error: msg})
}
