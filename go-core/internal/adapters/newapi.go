package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/netx"
	"relayhub/internal/secure"
)

var (
	errStepUpUnsupported      = errors.New("站点不支持自动 step-up 验证")
	ErrPerfMetricsUnsupported = errors.New("站点不支持性能指标接口")
)

type PerfSuccessPoint struct {
	TS          int64   `json:"ts"`
	SuccessRate float64 `json:"success_rate"`
}

type PerfSummaryStats struct {
	AvgLatencyMs int64    `json:"avg_latency_ms"`
	SuccessRate  *float64 `json:"success_rate"`
	AvgTps       float64  `json:"avg_tps"`
}

type PerfModelSummary struct {
	ModelName           string             `json:"model_name"`
	AvgLatencyMs        int64              `json:"avg_latency_ms"`
	SuccessRate         float64            `json:"success_rate"`
	AvgTps              float64            `json:"avg_tps"`
	RecentSuccessSeries []PerfSuccessPoint `json:"recent_success_series,omitempty"`
}

type PerfSummaryData struct {
	Summary             *PerfSummaryStats             `json:"summary,omitempty"`
	WindowStart         int64                         `json:"window_start,omitempty"`
	WindowEnd           int64                         `json:"window_end,omitempty"`
	Models              []PerfModelSummary            `json:"models"`
	RecentSuccessSeries map[string][]PerfSuccessPoint `json:"recent_success_series,omitempty"`
}

type PerfSeriesPoint struct {
	TS           int64    `json:"ts"`
	AvgTtftMs    int64    `json:"avg_ttft_ms"`
	AvgLatencyMs int64    `json:"avg_latency_ms"`
	SuccessRate  *float64 `json:"success_rate"`
	AvgTps       float64  `json:"avg_tps"`
}

type PerfGroup struct {
	Group        string            `json:"group"`
	AvgTtftMs    int64             `json:"avg_ttft_ms"`
	AvgLatencyMs int64             `json:"avg_latency_ms"`
	SuccessRate  *float64          `json:"success_rate"`
	AvgTps       float64           `json:"avg_tps"`
	Series       []PerfSeriesPoint `json:"series"`
}

type PerfDetailData struct {
	Summary      *PerfSummaryStats `json:"summary,omitempty"`
	Series       []PerfSeriesPoint `json:"series,omitempty"`
	WindowStart  int64             `json:"window_start,omitempty"`
	WindowEnd    int64             `json:"window_end,omitempty"`
	ModelName    string            `json:"model_name"`
	SeriesSchema string            `json:"series_schema,omitempty"`
	Groups       []PerfGroup       `json:"groups"`
}

type NewAPI struct {
	Base
	statusLoaded bool
}

func NewNewAPI(client *netx.Client, site *model.Site, settings model.Settings, rule Rule) *NewAPI {
	a := &NewAPI{Base: Base{Client: client, Site: site, Settings: settings, Rule: rule}}
	a.QuotaPerUnit = model.DefaultQuotaPerUnit
	if rule.QuotaPerUnit > 0 {
		a.QuotaPerUnit = rule.QuotaPerUnit
	} else if site.QuotaPerUnit > 0 {
		a.QuotaPerUnit = site.QuotaPerUnit
	}
	return a
}

func (a *NewAPI) Name() string { return "newapi" }

func (a *NewAPI) statusData(ctx context.Context) (map[string]any, error) {
	if a.statusLoaded && a.Status != nil {
		return a.Status, nil
	}
	resp, err := a.Client.GetJSON(ctx, "/api/status")
	if err != nil {
		return nil, err
	}
	root := asMap(resp)
	if success, ok := root["success"].(bool); ok && !success {
		return nil, fmt.Errorf("站点状态接口返回失败: %s", asString(root["message"]))
	}
	data := asMap(root["data"])
	if len(data) == 0 {
		data = root
	}
	a.Status = data
	a.statusLoaded = true
	if q := asFloat(data["quota_per_unit"]); q > 0 {
		a.QuotaPerUnit = q
	}
	if a.Rule.QuotaPerUnit > 0 {
		a.QuotaPerUnit = a.Rule.QuotaPerUnit
	}
	return data, nil
}

func (a *NewAPI) Login(ctx context.Context, account, password string) (*LoginResult, error) {
	status, err := a.statusData(ctx)
	if err != nil {
		return nil, err
	}
	if v, ok := status["password_login_enabled"]; ok && !asBool(v) {
		return nil, fmt.Errorf("站点已关闭密码登录，请使用浏览器 Cookie 导入")
	}
	turnstilePath := ""
	if asBool(status["turnstile_check"]) {
		token, solveErr := a.solveTurnstile(ctx, asString(status["turnstile_site_key"]))
		if solveErr != nil {
			if errors.Is(solveErr, ErrAutoTurnstileUnavailable) {
				return nil, fmt.Errorf("站点启用了 Turnstile，但本机既无浏览器也无可用求解后端（检查 tools/cfsolve/challenge 是否存在），或请导入浏览器 Cookie")
			}
			return nil, fmt.Errorf("站点启用了 Turnstile，自动验证失败: %v", solveErr)
		}
		turnstilePath = "turnstile=" + url.QueryEscape(token)
	}

	payload := map[string]any{
		"username": account,
		"password": password,
	}
	if extra := a.Rule.LoginExtra; len(extra) > 0 {
		for k, v := range extra {
			payload[k] = v
		}
	}

	encryptionEnabled := asBool(status["password_login_encryption_enabled"])
	var v2Cipher, legacyCipher string
	if encryptionEnabled {
		keyResp, err := a.Client.GetJSON(ctx, "/api/user/login/encryption-key")
		if err != nil {
			return nil, fmt.Errorf("获取登录加密公钥失败: %w", err)
		}
		keyData := asMap(asMap(keyResp)["data"])
		if asBool(keyData["enabled"]) {
			pub := asString(keyData["public_key"])
			kid := asString(keyData["kid"])
			v2Cipher, _ = secure.EncryptNewAPIPasswordV2(pub, password, kid)
			legacyCipher, _ = secure.EncryptNewAPIPasswordLegacy(pub, password)
			if v2Cipher == "" {
				return nil, fmt.Errorf("登录密码加密失败")
			}
			payload["password_encrypted"] = v2Cipher
			payload["encryption_key_id"] = kid
		}
	}

	loginPath := a.endpoint("login", "/api/user/login")
	if turnstilePath != "" {
		sep := "?"
		if strings.Contains(loginPath, "?") {
			sep = "&"
		}
		loginPath += sep + turnstilePath
	}
	loginMethod := a.Rule.LoginMethod
	if loginMethod == "" {
		loginMethod = "POST"
	}
	doLogin := func(p map[string]any) (map[string]any, bool) {
		resp, err := a.Client.SendJSON(ctx, loginMethod, loginPath, p)
		if err != nil {
			return map[string]any{"message": err.Error()}, false
		}
		root := asMap(resp)
		return root, asBool(root["success"])
	}
	root, ok := doLogin(payload)
	if !ok {
		msg := asString(root["message"])
		// Some forks only accept the legacy RSA-OAEP envelope.
		if v2Cipher != "" && legacyCipher != "" && looksLikeCryptoFailure(msg) {
			payload["password_encrypted"] = legacyCipher
			if retryRoot, retryOK := doLogin(payload); retryOK {
				root = retryRoot
				ok = true
			} else if m := asString(retryRoot["message"]); m != "" {
				msg = m
			}
		}
		if !ok {
			if msg == "" {
				msg = "登录失败，账号或密码不正确"
			}
			return nil, fmt.Errorf("%s", msg)
		}
	}
	data := asMap(root["data"])
	if token := asString(data["access_token"]); token != "" {
		a.Client.SetBearer(token, "Bearer")
	}
	user := asMap(data["user"])
	if len(user) == 0 {
		user = data
	}
	ov := a.overviewFromUser(user)
	if ov.AccountName == "" {
		ov.AccountName = account
	}
	a.Overview = ov
	a.Group = ov.Group
	if self, err := a.FetchOverview(ctx); err == nil {
		ov = self
	}

	checkin, _ := a.FetchCheckin(ctx)
	if checkin != nil {
		ov.CheckinEnabled = checkin.Enabled
		ov.CheckedInToday = checkin.CheckedIn
	}

	name, avatar, quotaPerUnit := a.FetchSiteMeta(ctx)
	return &LoginResult{
		Adapter:      "newapi",
		Overview:     ov,
		QuotaPerUnit: quotaPerUnit,
		SiteName:     name,
		SiteAvatar:   avatar,
	}, nil
}

// FetchSiteMeta resolves the site's display name, avatar, and quota unit.
func (a *NewAPI) FetchSiteMeta(ctx context.Context) (string, string, float64) {
	status, _ := a.statusData(ctx)
	name := asString(status["system_name"])
	logo := asString(status["logo"])
	avatar := ""
	if logo != "" {
		if strings.HasPrefix(logo, "data:") {
			avatar = logo
		} else {
			avatar = a.Client.FetchImage(ctx, logo)
		}
	}
	if name == "" || avatar == "" {
		brandName, brandAvatar := a.Client.FetchBranding(ctx)
		if name == "" {
			name = brandName
		}
		if avatar == "" {
			avatar = brandAvatar
		}
	}
	return name, avatar, a.QuotaPerUnit
}

func looksLikeCryptoFailure(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "invalid parameters") || strings.Contains(m, "encrypt") ||
		strings.Contains(m, "参数") || strings.Contains(m, "解密")
}

func (a *NewAPI) overviewFromUser(user map[string]any) *Overview {
	ov := &Overview{
		AccountName:  asString(user["username"]),
		DisplayName:  asString(user["display_name"]),
		Email:        asString(user["email"]),
		Group:        asString(user["group"]),
		Quota:        asFloat(user["quota"]),
		UsedQuota:    asFloat(user["used_quota"]),
		RequestCount: asInt64(user["request_count"]),
		Raw:          user,
	}
	if a.QuotaPerUnit <= 0 {
		a.QuotaPerUnit = model.DefaultQuotaPerUnit
	}
	ov.Balance = ov.Quota / a.QuotaPerUnit
	if a.Status != nil {
		ov.CheckinEnabled = asBool(a.Status["checkin_enabled"])
	}
	return ov
}

func (a *NewAPI) FetchOverview(ctx context.Context) (*Overview, error) {
	resp, err := a.Client.GetJSON(ctx, a.endpoint("self", "/api/user/self"))
	if err != nil {
		if he, ok := err.(*netx.Error); ok && (he.Status == 401 || he.Status == 403) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	root := asMap(resp)
	if !asBool(root["success"]) {
		msg := asString(root["message"])
		if strings.Contains(msg, "登录") || strings.Contains(strings.ToLower(msg), "unauthorized") || strings.Contains(strings.ToLower(msg), "auth") {
			return nil, ErrUnauthorized
		}
		return nil, fmt.Errorf("%s", msg)
	}
	user := asMap(root["data"])
	ov := a.overviewFromUser(user)
	if ov.Group == "" {
		ov.Group = "default"
	}
	a.Overview = ov
	a.Group = ov.Group
	if a.Status != nil {
		ov.CheckinEnabled = asBool(a.Status["checkin_enabled"])
	}
	return ov, nil
}

func (a *NewAPI) FetchTotals(ctx context.Context) (*Totals, error) {
	if a.Overview == nil {
		if _, err := a.FetchOverview(ctx); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	weekStart := todayStart.AddDate(0, 0, -6)
	today, err := a.sumQuota(ctx, todayStart.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	week, err := a.sumQuota(ctx, weekStart.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	return &Totals{
		Today:        today / a.QuotaPerUnit,
		Week:         week / a.QuotaPerUnit,
		Total:        a.Overview.UsedQuota / a.QuotaPerUnit,
		RequestCount: a.Overview.RequestCount,
	}, nil
}

func (a *NewAPI) sumQuota(ctx context.Context, start, end int64) (float64, error) {
	path := fmt.Sprintf("%s?type=2&start_timestamp=%d&end_timestamp=%d",
		a.endpoint("stat", "/api/log/self/stat"), start, end)
	resp, err := a.Client.GetJSON(ctx, path)
	if err != nil {
		return 0, err
	}
	root := asMap(resp)
	if !asBool(root["success"]) {
		return 0, fmt.Errorf("%s", asString(root["message"]))
	}
	return asFloat(asMap(root["data"])["quota"]), nil
}

func (a *NewAPI) FetchCheckin(ctx context.Context) (*CheckinStatus, error) {
	status, _ := a.statusData(ctx)
	if status != nil && !asBool(status["checkin_enabled"]) {
		return &CheckinStatus{Enabled: false, Known: true}, nil
	}
	path := a.endpoint("checkin", "/api/user/checkin") + "?month=" + time.Now().Format("2006-01")
	resp, err := a.Client.GetJSON(ctx, path)
	if err != nil && a.recoverClearance(ctx, err) {
		path = a.endpoint("checkin", "/api/user/checkin") + "?month=" + time.Now().Format("2006-01")
		resp, err = a.Client.GetJSON(ctx, path)
	}
	if err != nil {
		return &CheckinStatus{Enabled: true, Known: false}, nil
	}
	root := asMap(resp)
	if !asBool(root["success"]) {
		return &CheckinStatus{Enabled: true, Known: false}, nil
	}
	data := asMap(root["data"])
	stats := asMap(data["stats"])
	checked := asBool(stats["checked_in_today"])
	if _, ok := stats["checked_in_today"]; !ok {
		checked = asBool(data["checked_in_today"])
	}
	return &CheckinStatus{
		Enabled:   true,
		CheckedIn: checked,
		Known:     true,
		Total:     asInt64(stats["total_checkins"]),
		Quota:     asFloat(stats["total_quota"]),
	}, nil
}

// recoverClearance reuses the browser based Cloudflare solver after an API
// endpoint answered with a challenge. The clearance obtained during login is
// stored in the encrypted session; when it expires this restores it so the
// check-in call can be retried instead of being dropped.
func (a *NewAPI) recoverClearance(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	var challenge *netx.ChallengeError
	if !errors.As(err, &challenge) {
		return false
	}
	// Warm up the page that issues the clearance first (login), then the root.
	for _, warm := range []string{strings.TrimRight(a.Site.BaseURL, "/") + "/login", ""} {
		if a.Client.ForceClearance(ctx, warm) {
			return true
		}
	}
	return false
}

func (a *NewAPI) DoCheckin(ctx context.Context) (*CheckinResult, error) {
	method := a.Rule.CheckinMethod
	if method == "" {
		method = "POST"
	}
	path := a.endpoint("checkin_do", "/api/user/checkin")
	// Reuse the cf_clearance captured while logging in; only run the browser
	// when the cookie is missing or expired.
	a.Client.EnsureClearance(ctx, strings.TrimRight(a.Site.BaseURL, "/")+"/")
	turnstileEnabled := a.Status != nil && asBool(a.Status["turnstile_check"])
	buildPath := func() (string, error) {
		p := path
		if turnstileEnabled {
			token, err := a.solveTurnstile(ctx, asString(a.Status["turnstile_site_key"]))
			if err != nil {
				if errors.Is(err, ErrAutoTurnstileUnavailable) {
					return "", fmt.Errorf("签到需要 Turnstile，但本机既无浏览器也无可用求解后端（检查 tools/cfsolve/challenge），或请导入 Cookie")
				}
				return "", fmt.Errorf("签到 Turnstile 自动验证失败: %w", err)
			}
			p = appendQueryParam(p, "turnstile", token)
		}
		return p, nil
	}
	signedPath, err := buildPath()
	if err != nil {
		return nil, err
	}
	resp, err := a.Client.SendJSON(ctx, method, signedPath, map[string]any{})
	if err != nil && a.recoverClearance(ctx, err) {
		// The clearance is fresh now; a Turnstile token may have been consumed
		// by the rejected attempt, so mint a new one when the site uses it.
		retryPath := path
		if turnstileEnabled {
			if refreshed, buildErr := buildPath(); buildErr == nil {
				retryPath = refreshed
			}
		}
		resp, err = a.Client.SendJSON(ctx, method, retryPath, map[string]any{})
	}
	if err != nil {
		return nil, err
	}
	root := asMap(resp)
	if !asBool(root["success"]) {
		return &CheckinResult{Success: false, Message: asString(root["message"])}, nil
	}
	data := asMap(root["data"])
	return &CheckinResult{
		Success: true,
		Message: asString(root["message"]),
		Quota:   asFloat(data["quota_awarded"]),
	}, nil
}

func (a *NewAPI) FetchLogs(ctx context.Context, since, until int64, pageSize, maxPages int) ([]LogEntry, error) {
	if until <= 0 {
		until = time.Now().Unix()
	}
	if maxPages <= 0 {
		maxPages = 5
	}
	slices := BuildLogSlices(since, until, 7*24*3600, 60)
	var out []LogEntry
	remainingPages := maxPages
	for i := 0; i < len(slices) && remainingPages > 0; i++ {
		sl := slices[i]
		res, err := a.FetchLogWindow(ctx, LogWindowRequest{
			Since:    sl.StartTS,
			Until:    sl.EndTS,
			PageSize: pageSize,
			MaxPages: remainingPages,
		})
		if res != nil {
			out = append(out, res.Entries...)
			remainingPages -= res.PagesFetched
		}
		if err != nil {
			if errors.Is(err, ErrLogRangeLimit) {
				if sl.EndTS-sl.StartTS > 3600 {
					mid := sl.StartTS + (sl.EndTS-sl.StartTS)/2
					split := []model.LogSlice{
						{StartTS: mid, EndTS: sl.EndTS, NextPage: 1},
						{StartTS: sl.StartTS, EndTS: mid + 60, NextPage: 1},
					}
					slices = append(slices[:i+1], append(split, slices[i+1:]...)...)
					continue
				}
				// Minimum window still rejected: retry with start_timestamp=0.
				retryRes, retryErr := a.FetchLogWindow(ctx, LogWindowRequest{
					Since:          0,
					Until:          sl.EndTS,
					PageSize:       pageSize,
					MaxPages:       max(remainingPages, 1),
					ForceZeroSince: true,
				})
				if retryRes != nil {
					out = append(out, retryRes.Entries...)
					remainingPages -= retryRes.PagesFetched
				}
				if retryErr != nil {
					return DedupLogEntries(out), retryErr
				}
				break
			}
			return DedupLogEntries(out), err
		}
	}
	return DedupLogEntries(out), nil
}

func (a *NewAPI) FetchLogWindow(ctx context.Context, req LogWindowRequest) (*LogWindowResult, error) {
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = 100
	}
	// new-api clamps page_size to 100; using a larger value would make the
	// "short page" termination check stop after the first page.
	if pageSize > 100 {
		pageSize = 100
	}
	startPage := req.StartPage
	if startPage < 1 {
		startPage = 1
	}
	maxPages := req.MaxPages
	if maxPages <= 0 {
		maxPages = 5
	}
	pageDelay, backoffBase, maxWait429 := a.logTimings(req, 350*time.Millisecond)
	res := &LogWindowResult{PageSizeUsed: pageSize, NextEndTS: req.Until, NextPage: startPage}
	sinceParam := req.Since
	if req.ForceZeroSince || sinceParam < 0 {
		sinceParam = 0
	}
	seenAnonFP := map[string]int{}

	finalizeResume := func(lastCompletedPage int) {
		if res.PagesFetched == 0 {
			res.NextEndTS = req.Until
			res.NextPage = startPage
			return
		}
		if res.MinTS > 0 && res.MinTS < req.Until {
			res.NextEndTS = res.MinTS
			res.NextPage = 1
			return
		}
		res.NextEndTS = req.Until
		res.NextPage = lastCompletedPage + 1
	}

	for i := 0; i < maxPages; i++ {
		if i > 0 && pageDelay > 0 {
			if err := sleepWithContext(ctx, jitterDuration(pageDelay, 150*time.Millisecond)); err != nil {
				res.HasMore = true
				finalizeResume(startPage + i - 1)
				res.Entries = DedupLogEntries(res.Entries)
				return res, err
			}
		}
		page := startPage + i
		path := fmt.Sprintf("%s?p=%d&page_size=%d&type=2&start_timestamp=%d&end_timestamp=%d",
			a.endpoint("logs", "/api/log/self"), page, pageSize, sinceParam, req.Until)
		resp, decoded, err := doLogGetWithRetry(ctx, a.Client, path, backoffBase, maxWait429)
		if err != nil {
			res.HasMore = true
			finalizeResume(page - 1)
			res.Entries = DedupLogEntries(res.Entries)
			return res, err
		}
		root := asMap(decoded)
		if resp != nil && (resp.Status == 401 || resp.Status == 403) {
			res.HasMore = true
			finalizeResume(page - 1)
			res.Entries = DedupLogEntries(res.Entries)
			return res, ErrUnauthorized
		}
		if !asBool(root["success"]) {
			msg := asString(root["message"])
			if resp != nil && isAuthStatusOrMsg(resp.Status, msg) {
				res.HasMore = true
				finalizeResume(page - 1)
				res.Entries = DedupLogEntries(res.Entries)
				return res, ErrUnauthorized
			}
			if looksLikeLogRangeLimit(msg) {
				res.HasMore = true
				finalizeResume(page - 1)
				res.Entries = DedupLogEntries(res.Entries)
				return res, fmt.Errorf("%w: %s", ErrLogRangeLimit, msg)
			}
			res.HasMore = true
			finalizeResume(page - 1)
			res.Entries = DedupLogEntries(res.Entries)
			return res, fmt.Errorf("%s", msg)
		}

		data := asMap(root["data"])
		items := asSlice(data["items"])
		if items == nil {
			items = asSlice(root["data"])
		}
		total := asInt64(data["total"])
		if total > res.Total {
			res.Total = total
		}
		syntheticIDs := isSyntheticNewAPIDisplayIDs(items, (page-1)*pageSize)
		pageEntries := parseNewAPILogItems(items, syntheticIDs, a.QuotaPerUnit, seenAnonFP)
		var pageMinTS int64
		for _, entry := range pageEntries {
			if entry.TS > 0 {
				if pageMinTS == 0 || entry.TS < pageMinTS {
					pageMinTS = entry.TS
				}
				if res.MinTS == 0 || entry.TS < res.MinTS {
					res.MinTS = entry.TS
				}
				if entry.TS > res.MaxTS {
					res.MaxTS = entry.TS
				}
			}
		}
		if req.ForceZeroSince && req.Since > 0 {
			filtered := pageEntries[:0]
			for _, entry := range pageEntries {
				if entry.TS > 0 && entry.TS < req.Since {
					continue
				}
				filtered = append(filtered, entry)
			}
			pageEntries = filtered
		}
		res.Entries = append(res.Entries, pageEntries...)
		res.PagesFetched++

		if len(items) == 0 || len(items) < pageSize {
			res.HasMore = false
			break
		}
		if total > 0 && int64(page*pageSize) >= total {
			res.HasMore = false
			break
		}
		// When forced to query start_timestamp=0, stop paging once entries fall
		// clearly below req.Since so incremental syncs never scan full history.
		if req.ForceZeroSince && req.Since > 0 && pageMinTS > 0 && pageMinTS < req.Since-15 {
			res.HasMore = false
			break
		}
		// Large slice on page 1: stop here and let the caller split [Since, MinTS]
		// into narrower time windows instead of scanning deep SQL offsets.
		if i == 0 && startPage == 1 && total >= 2000 && req.Until-req.Since > 3600 && res.MinTS > req.Since && res.MinTS < req.Until {
			res.HasMore = true
			finalizeResume(page)
			break
		}
		if i == maxPages-1 {
			res.HasMore = true
			finalizeResume(page)
		}
	}
	res.Entries = DedupLogEntries(res.Entries)
	return res, nil
}

// isSyntheticNewAPIDisplayIDs detects new-api's assignDisplayLogIds numbering
// (id = startIdx + i + 1) so unstable row numbers are never used as ExtID.
func isSyntheticNewAPIDisplayIDs(items []any, startIdx int) bool {
	if len(items) == 0 {
		return false
	}
	for i, item := range items {
		m := asMap(item)
		if asInt64(m["id"]) != int64(startIdx+i+1) {
			return false
		}
	}
	return true
}

func canonicalNewAPILogHash(m map[string]any) string {
	clone := make(map[string]any, len(m))
	for k, v := range m {
		if k == "id" {
			continue
		}
		clone[k] = v
	}
	b, _ := json.Marshal(clone)
	return hashID(b)
}

func parseNewAPILogItems(items []any, syntheticIDs bool, quotaPerUnit float64, seenAnonFP map[string]int) []LogEntry {
	if len(items) == 0 {
		return nil
	}
	parsed := make([]LogEntry, 0, len(items))
	fps := make([]string, len(items))
	reqIDs := make([]string, len(items))
	rawIDs := make([]string, len(items))
	for i, item := range items {
		m := asMap(item)
		ts := asInt64(m["created_at"])
		if ts > 1_000_000_000_000 {
			ts /= 1000
		}
		reqID := strings.TrimSpace(asString(m["request_id"]))
		rawID := strings.TrimSpace(asString(m["id"]))
		rawBytes, _ := json.Marshal(m)
		quota := asFloat(m["quota"])
		parsed = append(parsed, LogEntry{
			TS:               ts,
			Model:            asString(m["model_name"]),
			Quota:            quota,
			CostSite:         quota / quotaPerUnit,
			PromptTokens:     asInt64(m["prompt_tokens"]),
			CompletionTokens: asInt64(m["completion_tokens"]),
			TokenName:        asString(m["token_name"]),
			RequestID:        reqID,
			RawJSON:          string(rawBytes),
		})
		fps[i] = canonicalNewAPILogHash(m)
		reqIDs[i] = reqID
		rawIDs[i] = rawID
	}
	// Iterate oldest-to-newest within the page so same-second anonymous records
	// receive stable ordinal suffixes even when newer logs prepend to page 1.
	for i := len(parsed) - 1; i >= 0; i-- {
		if !syntheticIDs && reqIDs[i] == "" && rawIDs[i] != "" {
			parsed[i].ExtID = rawIDs[i]
			continue
		}
		ext := "fp:" + fps[i]
		if reqIDs[i] == "" {
			key := strconv.FormatInt(parsed[i].TS, 10) + ":" + fps[i]
			occ := seenAnonFP[key]
			seenAnonFP[key] = occ + 1
			if occ > 0 {
				ext = ext + ":" + strconv.Itoa(occ)
			}
		}
		parsed[i].ExtID = ext
	}
	return parsed
}

var _ LogWindowFetcher = (*NewAPI)(nil)

func looksLikeLogRangeLimit(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "exceed") || strings.Contains(m, "time range") ||
		strings.Contains(m, "时间范围") || strings.Contains(m, "超过")
}

func (a *NewAPI) FetchModels(ctx context.Context) ([]PriceEntry, error) {
	resp, err := a.Client.GetJSON(ctx, a.endpoint("pricing", "/api/pricing"))
	if err != nil {
		return nil, err
	}
	root := asMap(resp)
	if !asBool(root["success"]) {
		return nil, fmt.Errorf("%s", asString(root["message"]))
	}
	items := asSlice(root["data"])
	if items == nil {
		items = asSlice(asMap(root["data"])["data"])
	}
	groupRatios := asMap(root["group_ratio"])
	group := a.Group
	if group == "" && a.Overview != nil {
		group = a.Overview.Group
	}
	groupRatio := 1.0
	if group != "" {
		if v, ok := groupRatios[group]; ok {
			groupRatio = asFloat(v)
		} else if v, ok := groupRatios["default"]; ok {
			groupRatio = asFloat(v)
		}
	} else if v, ok := groupRatios["default"]; ok {
		groupRatio = asFloat(v)
	}
	if groupRatio == 0 {
		groupRatio = 1
	}
	multiplier := 1.0
	if a.Rule.PriceMultiplier > 0 {
		multiplier = a.Rule.PriceMultiplier
	}
	if a.QuotaPerUnit <= 0 {
		a.QuotaPerUnit = model.DefaultQuotaPerUnit
	}
	var out []PriceEntry
	for _, item := range items {
		m := asMap(item)
		name := asString(m["model_name"])
		if name == "" {
			continue
		}
		quotaType := int(asInt64(m["quota_type"]))
		ratio := asFloat(m["model_ratio"])
		modelPrice := asFloat(m["model_price"])
		completion := asFloat(m["completion_ratio"])
		if completion <= 0 {
			completion = 1
		}
		entry := PriceEntry{
			ModelName:       name,
			QuotaType:       quotaType,
			Ratio:           ratio,
			CompletionRatio: completion,
			GroupRatio:      groupRatio,
		}
		if a.Rule.PriceMode == "direct" {
			entry.InputPrice = ratio * groupRatio * multiplier
			entry.OutputPrice = entry.InputPrice * completion
			entry.PerCallPrice = modelPrice * groupRatio * multiplier
		} else if quotaType == 1 || (modelPrice > 0 && ratio <= 0) {
			entry.PerCallPrice = modelPrice * groupRatio * multiplier
		} else {
			entry.InputPrice = ratio * 1_000_000 / a.QuotaPerUnit * groupRatio * multiplier
			entry.OutputPrice = entry.InputPrice * completion
		}
		rawBytes, _ := json.Marshal(m)
		entry.RawJSON = string(rawBytes)
		out = append(out, entry)
	}
	return out, nil
}

func (a *NewAPI) ChangePassword(ctx context.Context, oldPassword, newPassword string) error {
	// Current new-api requires a one-time step-up proof for password changes.
	// Older / one-api style forks do not expose /api/verify, so fall back to the
	// legacy direct update when the endpoint is missing.
	proof, proofErr := a.acquirePasswordChangeProof(ctx, oldPassword)
	if proofErr != nil && !errors.Is(proofErr, errStepUpUnsupported) {
		return proofErr
	}
	if proof != "" {
		a.Client.SetHeader("X-Security-Proof", proof)
		defer a.Client.DelHeader("X-Security-Proof")
		return a.putPassword(ctx, oldPassword, newPassword, true)
	}
	return a.putPassword(ctx, oldPassword, newPassword, false)
}

// acquirePasswordChangeProof runs the password branch of new-api's universal
// step-up flow:
//
//	GET  /api/verify/methods?scope=account.password.change
//	POST /api/verify {method:"password", password:...}
//
// It returns errStepUpUnsupported when the site has no verify endpoint, so the
// caller can keep compatibility with older forks.
func (a *NewAPI) acquirePasswordChangeProof(ctx context.Context, password string) (string, error) {
	resp, err := a.Client.GetJSON(ctx, "/api/verify/methods?scope=account.password.change")
	if err != nil {
		if endpointMissing(err) {
			return "", errStepUpUnsupported
		}
		return "", errStepUpUnsupported
	}
	root := asMap(resp)
	if !asBool(root["success"]) {
		return "", errStepUpUnsupported
	}
	req := asMap(root["data"])
	methods := asSlice(req["methods"])
	passwordAvailable := false
	var seen []string
	for _, item := range methods {
		m := asMap(item)
		name := strings.TrimSpace(asString(m["method"]))
		if name == "" {
			continue
		}
		seen = append(seen, name)
		if name == "password" && asBool(m["available"]) {
			passwordAvailable = true
		}
	}
	if !passwordAvailable {
		if len(seen) == 1 && seen[0] == "password" {
			return "", fmt.Errorf("站点关闭了密码验证，无法自动改密；请开启密码登录或导入浏览器 Cookie")
		}
		if len(seen) > 0 {
			return "", fmt.Errorf("站点要求 %s 二次验证，无法仅用密码自动改密；请在站点后台手动修改", strings.Join(seen, " / "))
		}
		return "", fmt.Errorf("站点要求二次验证，无法仅用密码自动改密；请在站点后台手动修改")
	}

	payload := map[string]any{
		"method": "password",
		"scope":  "account.password.change",
	}
	if asBool(req["password_encryption_enabled"]) {
		keyResp, err := a.Client.GetJSON(ctx, "/api/user/login/encryption-key")
		if err != nil {
			return "", fmt.Errorf("获取二次验证加密公钥失败: %w", err)
		}
		keyData := asMap(asMap(keyResp)["data"])
		if !asBool(keyData["enabled"]) {
			return "", fmt.Errorf("站点声明启用密码加密，但未返回加密公钥")
		}
		cipher, err := secure.EncryptNewAPIPasswordV2(asString(keyData["public_key"]), password, asString(keyData["kid"]))
		if err != nil || cipher == "" {
			return "", fmt.Errorf("二次验证密码加密失败")
		}
		payload["password_encrypted"] = cipher
		payload["encryption_key_id"] = asString(keyData["kid"])
	} else {
		payload["password"] = password
	}

	verifyResp, err := a.Client.SendJSON(ctx, "POST", "/api/verify", payload)
	if err != nil {
		if endpointMissing(err) {
			return "", errStepUpUnsupported
		}
		return "", err
	}
	verifyRoot := asMap(verifyResp)
	if !asBool(verifyRoot["success"]) {
		msg := asString(verifyRoot["message"])
		if msg == "" {
			msg = "二次验证失败"
		}
		return "", fmt.Errorf("%s", msg)
	}
	proof := asString(asMap(verifyRoot["data"])["proof_token"])
	if proof == "" {
		return "", fmt.Errorf("站点未返回二次验证 proof_token")
	}
	return proof, nil
}

func endpointMissing(err error) bool {
	var he *netx.Error
	if errors.As(err, &he) {
		if he.Status == 404 || he.Status == 405 || he.Status == 501 {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "不是 json") || strings.Contains(msg, "not found") ||
		strings.Contains(msg, "404 page not found")
}

// putPassword sends the password update. stepUp uses the minimal payload
// (current new-api validates username/display_name separately); legacy keeps
// the broader payload first for old forks and retries minimal.
func (a *NewAPI) putPassword(ctx context.Context, oldPassword, newPassword string, stepUp bool) error {
	endpoint := a.endpoint("password", "/api/user/self")
	method := a.Rule.PasswordMethod
	if method == "" {
		method = "PUT"
	}
	payload := map[string]any{
		"password":          newPassword,
		"original_password": oldPassword,
	}
	if !stepUp {
		payload["username"] = a.overviewUsername()
		payload["display_name"] = a.OverviewDisplayName()
	}
	resp, err := a.Client.SendJSON(ctx, method, endpoint, payload)
	if err != nil {
		return err
	}
	root := asMap(resp)
	if asBool(root["success"]) {
		return nil
	}
	msg := asString(root["message"])
	if stepUp {
		if msg == "" {
			msg = "站点拒绝了改密请求"
		}
		return fmt.Errorf("%s", msg)
	}
	// Older forks accept a minimal payload without username/display_name.
	alt := map[string]any{"password": newPassword, "original_password": oldPassword}
	if resp2, err2 := a.Client.SendJSON(ctx, method, endpoint, alt); err2 == nil {
		r2 := asMap(resp2)
		if asBool(r2["success"]) {
			return nil
		}
		if m2 := asString(r2["message"]); m2 != "" {
			msg = m2
		}
	}
	if msg == "" {
		msg = "站点拒绝了改密请求"
	}
	return fmt.Errorf("%s", msg)
}

func (a *NewAPI) overviewUsername() string {
	if a.Overview != nil && a.Overview.AccountName != "" {
		return a.Overview.AccountName
	}
	return a.Site.Account
}

func (a *NewAPI) OverviewDisplayName() string {
	if a.Overview == nil {
		return ""
	}
	if a.Overview.DisplayName != "" {
		return a.Overview.DisplayName
	}
	return a.Overview.AccountName
}

var _ Adapter = (*NewAPI)(nil)

const maxNewAPIPerfRecentModels = 50

// FetchPerfMetricsSummary queries New API's /api/perf-metrics/summary endpoint.
// It returns ErrPerfMetricsUnsupported when the upstream fork does not expose
// this endpoint.
func (a *NewAPI) FetchPerfMetricsSummary(ctx context.Context, hours int, recentModels []string) (*PerfSummaryData, error) {
	if hours <= 0 {
		hours = 24
	}
	chunks := [][]string{nil}
	if len(recentModels) > 0 {
		chunks = chunks[:0]
		for i := 0; i < len(recentModels); i += maxNewAPIPerfRecentModels {
			end := i + maxNewAPIPerfRecentModels
			if end > len(recentModels) {
				end = len(recentModels)
			}
			chunks = append(chunks, recentModels[i:end])
		}
	}

	out := &PerfSummaryData{
		Models:              []PerfModelSummary{},
		RecentSuccessSeries: map[string][]PerfSuccessPoint{},
	}
	seenModel := map[string]bool{}
	for idx, chunk := range chunks {
		vals := url.Values{}
		vals.Set("hours", strconv.Itoa(hours))
		for _, m := range chunk {
			m = strings.TrimSpace(m)
			if m != "" {
				vals.Add("recent_model", m)
			}
		}
		path := "/api/perf-metrics/summary?" + vals.Encode()
		resp, err := a.Client.GetJSON(ctx, path)
		if err != nil {
			var he *netx.Error
			if errors.As(err, &he) && (he.Status == 401 || he.Status == 403) {
				return nil, ErrUnauthorized
			}
			if endpointMissing(err) {
				return nil, ErrPerfMetricsUnsupported
			}
			return nil, err
		}
		rawBytes, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		var env struct {
			Success bool            `json:"success"`
			Message string          `json:"message"`
			Data    PerfSummaryData `json:"data"`
		}
		if err := json.Unmarshal(rawBytes, &env); err != nil {
			return nil, err
		}
		if !env.Success {
			msg := strings.ToLower(env.Message)
			if strings.Contains(msg, "not found") || strings.Contains(msg, "disabled") {
				return nil, ErrPerfMetricsUnsupported
			}
			if strings.Contains(msg, "unauthoriz") || strings.Contains(msg, "登录") {
				return nil, ErrUnauthorized
			}
			return nil, fmt.Errorf("%s", env.Message)
		}
		if idx == 0 {
			out.Summary = env.Data.Summary
			out.WindowStart = env.Data.WindowStart
			out.WindowEnd = env.Data.WindowEnd
		}
		for _, m := range env.Data.Models {
			if m.ModelName == "" || seenModel[m.ModelName] {
				continue
			}
			seenModel[m.ModelName] = true
			out.Models = append(out.Models, m)
		}
		for k, series := range env.Data.RecentSuccessSeries {
			if k != "" && len(series) > 0 {
				out.RecentSuccessSeries[k] = series
			}
		}
	}
	return out, nil
}

// FetchPerfMetrics queries New API's /api/perf-metrics endpoint for one model.
func (a *NewAPI) FetchPerfMetrics(ctx context.Context, modelName string, hours int) (*PerfDetailData, error) {
	if strings.TrimSpace(modelName) == "" {
		return nil, errors.New("model_name is required")
	}
	if hours <= 0 {
		hours = 24
	}
	vals := url.Values{}
	vals.Set("model", modelName)
	vals.Set("hours", strconv.Itoa(hours))
	path := "/api/perf-metrics?" + vals.Encode()
	resp, err := a.Client.GetJSON(ctx, path)
	if err != nil {
		var he *netx.Error
		if errors.As(err, &he) && (he.Status == 401 || he.Status == 403) {
			return nil, ErrUnauthorized
		}
		if endpointMissing(err) {
			return nil, ErrPerfMetricsUnsupported
		}
		return nil, err
	}
	rawBytes, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	var env struct {
		Success bool           `json:"success"`
		Message string         `json:"message"`
		Data    PerfDetailData `json:"data"`
	}
	if err := json.Unmarshal(rawBytes, &env); err != nil {
		return nil, err
	}
	if !env.Success {
		msg := strings.ToLower(env.Message)
		if strings.Contains(msg, "not found") || strings.Contains(msg, "disabled") {
			return nil, ErrPerfMetricsUnsupported
		}
		if strings.Contains(msg, "unauthoriz") || strings.Contains(msg, "登录") {
			return nil, ErrUnauthorized
		}
		return nil, fmt.Errorf("%s", env.Message)
	}
	return &env.Data, nil
}
