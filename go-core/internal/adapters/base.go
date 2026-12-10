package adapters

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"relayhub/internal/browserauto"
	"relayhub/internal/captcha"
	"relayhub/internal/model"
	"relayhub/internal/netx"
)

var (
	ErrUnauthorized  = errors.New("登录状态已失效")
	ErrLogRangeLimit = errors.New("日志查询时间范围受限")
)

type Overview struct {
	AccountName    string         `json:"account_name"`
	DisplayName    string         `json:"display_name"`
	Email          string         `json:"email"`
	Group          string         `json:"group"`
	Quota          float64        `json:"quota"`
	UsedQuota      float64        `json:"used_quota"`
	Balance        float64        `json:"balance"`
	RequestCount   int64          `json:"request_count"`
	CheckinEnabled bool           `json:"checkin_enabled"`
	CheckedInToday bool           `json:"checked_in_today"`
	Raw            map[string]any `json:"-"`
}

type Totals struct {
	Today        float64 `json:"today"`
	Week         float64 `json:"week"`
	Total        float64 `json:"total"`
	RequestCount int64   `json:"request_count"`
}

type CheckinStatus struct {
	Enabled   bool    `json:"enabled"`
	CheckedIn bool    `json:"checked_in"`
	Known     bool    `json:"known"`
	Total     int64   `json:"total_checkins"`
	Quota     float64 `json:"total_quota"`
}

type CheckinResult struct {
	Success bool    `json:"success"`
	Message string  `json:"message"`
	Quota   float64 `json:"quota_awarded"`
}

type LogEntry struct {
	ExtID            string
	TS               int64
	Model            string
	Quota            float64
	CostSite         float64
	PromptTokens     int64
	CompletionTokens int64
	TokenName        string
	RequestID        string
	RawJSON          string
}

type PriceEntry struct {
	ModelName       string
	QuotaType       int
	InputPrice      float64
	OutputPrice     float64
	PerCallPrice    float64
	Ratio           float64
	CompletionRatio float64
	GroupRatio      float64
	RawJSON         string
}

type LoginResult struct {
	Adapter      string
	Overview     *Overview
	QuotaPerUnit float64
	SiteName     string
	SiteAvatar   string
	AccessToken  string
}

type LogWindowRequest struct {
	Since          int64
	Until          int64
	PageSize       int
	StartPage      int
	MaxPages       int
	ForceZeroSince bool
	PageDelay      time.Duration
	BackoffBase    time.Duration
	MaxWait429     time.Duration
}

type LogWindowResult struct {
	Entries      []LogEntry
	Total        int64
	PagesFetched int
	HasMore      bool
	NextEndTS    int64
	NextPage     int
	MinTS        int64
	MaxTS        int64
	PageSizeUsed int
}

type LogWindowFetcher interface {
	FetchLogWindow(ctx context.Context, req LogWindowRequest) (*LogWindowResult, error)
}

type Adapter interface {
	Name() string
	Login(ctx context.Context, account, password string) (*LoginResult, error)
	FetchOverview(ctx context.Context) (*Overview, error)
	FetchTotals(ctx context.Context) (*Totals, error)
	FetchCheckin(ctx context.Context) (*CheckinStatus, error)
	DoCheckin(ctx context.Context) (*CheckinResult, error)
	FetchLogs(ctx context.Context, since, until int64, pageSize, maxPages int) ([]LogEntry, error)
	FetchModels(ctx context.Context) ([]PriceEntry, error)
	ChangePassword(ctx context.Context, oldPassword, newPassword string) error
	ExportSession() (string, error)
	Close()
}

type Base struct {
	Client         *netx.Client
	Site           *model.Site
	Settings       model.Settings
	Rule           Rule
	Proxy          string
	proxyPinned    bool
	Status         map[string]any
	Overview       *Overview
	QuotaPerUnit   float64
	Group          string
	Pooled         bool
	LogPageDelay   time.Duration
	LogBackoffBase time.Duration
	LogMaxWait429  time.Duration
}

// SetProxy pins the effective proxy for this adapter instance. The site level
// "use proxy" switch feeds this value; an empty string means a direct
// connection even when a global proxy is configured.
func (b *Base) SetProxy(proxy string) {
	b.Proxy = strings.TrimSpace(proxy)
	b.proxyPinned = true
}

// EffectiveProxy returns the pinned per-site proxy, otherwise the global
// settings proxy.
func (b *Base) EffectiveProxy() string {
	if b.proxyPinned {
		return b.Proxy
	}
	return strings.TrimSpace(b.Settings.Proxy)
}

func (b *Base) SetPooled(v bool) {
	b.Pooled = v
}

func (b *Base) Close() {
	if b.Client != nil && !b.Pooled {
		b.Client.Close()
	}
}

func (b *Base) ExportSession() (string, error) {
	if b.Client == nil {
		return "", nil
	}
	return b.Client.ExportSession()
}

func (b *Base) ApplyRuleHeaders() {
	for key, value := range b.Rule.Headers {
		b.Client.SetHeader(key, value)
	}
}

var ErrAutoTurnstileUnavailable = errors.New("本机未找到 Chrome/Edge，且未配置第三方验证码后备")

// solveTurnstile automatically drives a locally installed Chrome/Edge to
// complete the challenge. No user selection or API key is required. A
// third-party CAPTCHA service remains an optional fallback for headless
// servers without a browser.
func (b *Base) solveTurnstile(ctx context.Context, siteKey string) (string, error) {
	timeout := time.Duration(b.Settings.CaptchaTimeout) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	pageURL := strings.TrimRight(b.Site.BaseURL, "/") + "/login"
	result, browserErr := browserauto.SolveTurnstile(ctx, pageURL, siteKey, timeout, b.EffectiveProxy())
	if browserErr == nil && result != nil && result.Token != "" {
		if len(result.Cookies) > 0 {
			cookies := make([]netx.CookieState, 0, len(result.Cookies))
			for _, ck := range result.Cookies {
				cookies = append(cookies, netx.CookieState{
					Name: ck.Name, Value: ck.Value, Domain: ck.Domain, Path: ck.Path,
					Secure: ck.Secure, HTTPOnly: ck.HTTPOnly,
				})
			}
			b.Client.SetCookies(cookies)
		}
		return result.Token, nil
	}
	solver := captcha.New(b.Settings.CaptchaProvider, b.Settings.CaptchaBaseURL, b.Settings.CaptchaAPIKey, timeout)
	if solver.Configured() {
		token, err := solver.SolveTurnstile(ctx, pageURL, siteKey)
		if err == nil && token != "" {
			return token, nil
		}
		if err != nil {
			browserErr = fmt.Errorf("%v；第三方后备: %v", browserErr, err)
		}
	}
	if errors.Is(browserErr, browserauto.ErrBrowserNotFound) {
		return "", ErrAutoTurnstileUnavailable
	}
	if browserErr == nil {
		browserErr = errors.New("Turnstile 未返回 token")
	}
	return "", fmt.Errorf("自动浏览器验证失败: %w", browserErr)
}

func appendQueryParam(path, key, value string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + url.QueryEscape(key) + "=" + url.QueryEscape(value)
}

func (b *Base) endpoint(key, fallback string) string {
	switch key {
	case "login":
		if b.Rule.LoginPath != "" {
			return b.Rule.LoginPath
		}
	case "self":
		if b.Rule.SelfPath != "" {
			return b.Rule.SelfPath
		}
	case "pricing":
		if b.Rule.PricingPath != "" {
			return b.Rule.PricingPath
		}
	case "logs":
		if b.Rule.LogsPath != "" {
			return b.Rule.LogsPath
		}
	case "stat":
		if b.Rule.StatPath != "" {
			return b.Rule.StatPath
		}
	case "checkin":
		if b.Rule.CheckinPath != "" {
			return b.Rule.CheckinPath
		}
	case "checkin_do":
		if b.Rule.CheckinDoPath != "" {
			return b.Rule.CheckinDoPath
		}
	case "password":
		if b.Rule.PasswordPath != "" {
			return b.Rule.PasswordPath
		}
	}
	return fallback
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	case bool:
		if x {
			return 1
		}
	}
	return 0
}

func asInt64(v any) int64 {
	return int64(math.Round(asFloat(v)))
}

func asBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "true" || s == "1" || s == "yes"
	}
	return false
}

func dig(v any, path ...string) any {
	cur := v
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[key]
	}
	return cur
}

func hashID(raw []byte) string {
	sum := sha1.Sum(raw)
	return hex.EncodeToString(sum[:10])
}

func round(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}

// BuildLogSlices splits [since, until] into newest-first windows of at most
// maxSpan seconds, overlapping adjacent slices to avoid boundary misses.
func BuildLogSlices(since, until, maxSpan, overlap int64) []model.LogSlice {
	if until <= 0 {
		until = time.Now().Unix()
	}
	if since < 0 {
		since = 0
	}
	if since > until {
		since = until
	}
	if maxSpan <= 0 {
		return []model.LogSlice{{StartTS: since, EndTS: until, NextPage: 1}}
	}
	if overlap < 0 {
		overlap = 0
	}
	var slices []model.LogSlice
	curEnd := until
	for curEnd >= since {
		curStart := curEnd - maxSpan
		if curStart < since {
			curStart = since
		}
		slices = append(slices, model.LogSlice{
			StartTS:  curStart,
			EndTS:    curEnd,
			NextPage: 1,
		})
		if curStart <= since {
			break
		}
		nextEnd := curStart + overlap
		if nextEnd >= curEnd {
			nextEnd = curStart - 1
		}
		curEnd = nextEnd
	}
	if len(slices) == 0 {
		slices = append(slices, model.LogSlice{StartTS: since, EndTS: until, NextPage: 1})
	}
	return slices
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func jitterDuration(base time.Duration, maxExtra time.Duration) time.Duration {
	if maxExtra <= 0 {
		return base
	}
	return base + time.Duration(rand.Int63n(int64(maxExtra)+1))
}

func isAuthStatusOrMsg(status int, msg string) bool {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return true
	}
	m := strings.ToLower(msg)
	return strings.Contains(msg, "登录") || strings.Contains(msg, "未授权") ||
		strings.Contains(m, "unauthorized") || strings.Contains(m, "forbidden") ||
		strings.Contains(m, "token expired") || strings.Contains(m, "invalid token") ||
		strings.Contains(m, "not logged in") || strings.Contains(m, "session")
}

func (b *Base) logTimings(req LogWindowRequest, defaultPageDelay time.Duration) (pageDelay, backoffBase, maxWait429 time.Duration) {
	pageDelay = req.PageDelay
	if pageDelay == 0 {
		if b.LogPageDelay > 0 {
			pageDelay = b.LogPageDelay
		} else {
			pageDelay = defaultPageDelay
		}
	} else if pageDelay < 0 {
		pageDelay = 0
	}
	backoffBase = req.BackoffBase
	if backoffBase <= 0 {
		if b.LogBackoffBase > 0 {
			backoffBase = b.LogBackoffBase
		} else {
			backoffBase = 2 * time.Second
		}
	}
	maxWait429 = req.MaxWait429
	if maxWait429 <= 0 {
		if b.LogMaxWait429 > 0 {
			maxWait429 = b.LogMaxWait429
		} else {
			maxWait429 = 20 * time.Second
		}
	}
	return pageDelay, backoffBase, maxWait429
}

func doLogGetWithRetry(ctx context.Context, client *netx.Client, path string, backoffBase, maxWait429 time.Duration) (*netx.Response, any, error) {
	const maxRetries = 3
	for attempt := 0; attempt <= maxRetries; attempt++ {
		resp, decoded, err := client.GetJSONResponse(ctx, path)
		if err == nil {
			return resp, decoded, nil
		}
		var chalErr *netx.ChallengeError
		if errors.As(err, &chalErr) {
			return nil, nil, err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, err
		}
		var ne *netx.Error
		if errors.As(err, &ne) {
			if ne.Status == http.StatusUnauthorized || ne.Status == http.StatusForbidden {
				return resp, decoded, ErrUnauthorized
			}
			if ne.IsRateLimited() {
				wait := ne.RetryAfter
				if wait <= 0 {
					wait = backoffBase * (1 << attempt)
				}
				wait = jitterDuration(wait, wait/4)
				if wait > maxWait429 || attempt == maxRetries {
					return resp, decoded, err
				}
				if sleepErr := sleepWithContext(ctx, wait); sleepErr != nil {
					return nil, nil, sleepErr
				}
				continue
			}
			if ne.Status >= 400 && ne.Status < 500 && ne.Status != http.StatusRequestTimeout {
				return resp, decoded, err
			}
		}
		if attempt == maxRetries {
			return resp, decoded, err
		}
		wait := jitterDuration(backoffBase*(1<<attempt), backoffBase/2)
		if wait > maxWait429 {
			wait = maxWait429
		}
		if sleepErr := sleepWithContext(ctx, wait); sleepErr != nil {
			return nil, nil, sleepErr
		}
	}
	return nil, nil, errors.New("日志请求重试耗尽")
}

func DedupLogEntries(entries []LogEntry) []LogEntry {
	if len(entries) <= 1 {
		return entries
	}
	seen := make(map[string]struct{}, len(entries))
	out := make([]LogEntry, 0, len(entries))
	for _, e := range entries {
		if _, ok := seen[e.ExtID]; ok {
			continue
		}
		seen[e.ExtID] = struct{}{}
		out = append(out, e)
	}
	return out
}
