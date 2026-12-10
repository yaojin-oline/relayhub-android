package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/netx"
)

type Sub2API struct {
	Base
}

func NewSub2API(client *netx.Client, site *model.Site, settings model.Settings, rule Rule) *Sub2API {
	a := &Sub2API{Base: Base{Client: client, Site: site, Settings: settings, Rule: rule}}
	a.QuotaPerUnit = 1
	return a
}

func (a *Sub2API) Name() string { return "sub2api" }

func (a *Sub2API) envelope(resp any) (map[string]any, error) {
	root := asMap(resp)
	if codeVal, ok := root["code"]; ok {
		switch c := codeVal.(type) {
		case string:
			sc := strings.TrimSpace(c)
			if sc != "" && sc != "0" {
				return root, sub2apiErrorFromCode(sc, root)
			}
		default:
			if n := asInt64(c); n != 0 {
				return root, sub2apiErrorFromCode(asString(n), root)
			}
		}
	}
	if errStr := strings.TrimSpace(asString(root["error"])); errStr != "" {
		msg := strings.TrimSpace(asString(root["message"]))
		if msg == "" {
			msg = errStr
		}
		if strings.Contains(strings.ToLower(errStr), "rate limit") || strings.Contains(strings.ToLower(msg), "too many requests") {
			return root, &netx.Error{Status: 429, Message: msg}
		}
		return root, fmt.Errorf("%s", msg)
	}
	return root, nil
}

func sub2apiErrorFromCode(code string, root map[string]any) error {
	msg := strings.TrimSpace(asString(root["message"]))
	if msg == "" {
		msg = strings.TrimSpace(asString(root["reason"]))
	}
	if msg == "" {
		msg = "sub2api 请求失败"
	}
	upper := strings.ToUpper(strings.TrimSpace(code))
	switch upper {
	case "429", "RATE_LIMITED":
		return &netx.Error{Status: 429, Message: msg}
	case "401", "403", "UNAUTHORIZED", "TOKEN_EXPIRED", "INVALID_TOKEN", "FORBIDDEN":
		return ErrUnauthorized
	}
	if isAuthStatusOrMsg(0, msg) {
		return ErrUnauthorized
	}
	return fmt.Errorf("%s", msg)
}

func (a *Sub2API) Login(ctx context.Context, account, password string) (*LoginResult, error) {
	loginMethod := a.Rule.LoginMethod
	if loginMethod == "" {
		loginMethod = "POST"
	}
	payload := map[string]any{
		"email":    account,
		"password": password,
	}
	// sub2api exposes the enabled captcha providers publicly. Turnstile is
	// completed automatically with the local Chrome/Edge browser; Tencent and
	// Aliyun widgets are not supported.
	if pub, err := a.Client.GetJSON(ctx, "/api/v1/settings/public"); err == nil {
		data := asMap(asMap(pub)["data"])
		if asBool(data["turnstile_enabled"]) {
			token, solveErr := a.solveTurnstile(ctx, asString(data["turnstile_site_key"]))
			if solveErr != nil {
				if errors.Is(solveErr, ErrAutoTurnstileUnavailable) {
					return nil, fmt.Errorf("站点启用了 Turnstile，但本机既无浏览器也无可用求解后端（检查 tools/cfsolve/challenge 是否存在），或请导入浏览器 Cookie")
				}
				return nil, fmt.Errorf("站点启用了 Turnstile，自动验证失败: %v", solveErr)
			}
			payload["turnstile_token"] = token
		}
		if asBool(data["tencent_captcha_enabled"]) || asBool(data["aliyun_captcha_enabled"]) {
			return nil, fmt.Errorf("站点启用了腾讯/阿里云验证码，暂不支持自动登录；请导入浏览器 Cookie")
		}
	}
	resp, err := a.Client.SendJSON(ctx, loginMethod, a.endpoint("login", "/api/v1/auth/login"), payload)
	if err != nil {
		return nil, err
	}
	root, err := a.envelope(resp)
	if err != nil {
		return nil, err
	}
	data := asMap(root["data"])
	if asBool(data["requires_2fa"]) || asBool(data["requires_totp"]) || asBool(data["two_factor_required"]) {
		return nil, fmt.Errorf("该站点账号启用了 2FA，无法自动登录")
	}
	token := asString(data["access_token"])
	if token == "" {
		return nil, fmt.Errorf("站点未返回 access_token，登录失败")
	}
	a.Client.SetBearer(token, asString(data["token_type"]))
	if user := asMap(data["user"]); len(user) > 0 {
		a.Overview = a.overviewFromUser(user)
	}
	ov, err := a.FetchOverview(ctx)
	if err != nil {
		if a.Overview == nil {
			return nil, err
		}
		ov = a.Overview
	}
	name, avatar, _ := a.FetchSiteMeta(ctx)
	return &LoginResult{
		Adapter:     "sub2api",
		Overview:    ov,
		SiteName:    name,
		SiteAvatar:  avatar,
		AccessToken: token,
	}, nil
}

// FetchSiteMeta resolves the site's display name and avatar.
func (a *Sub2API) FetchSiteMeta(ctx context.Context) (string, string, float64) {
	name, avatar := a.Client.FetchBranding(ctx)
	if name == "" && a.Overview != nil {
		name = a.Overview.DisplayName
		if name == "" {
			name = a.Overview.AccountName
		}
	}
	return name, avatar, a.QuotaPerUnit
}

func (a *Sub2API) overviewFromUser(user map[string]any) *Overview {
	return &Overview{
		AccountName:  asString(user["username"]),
		DisplayName:  asString(user["username"]),
		Email:        asString(user["email"]),
		Balance:      asFloat(user["balance"]),
		UsedQuota:    0,
		RequestCount: 0,
		Raw:          user,
	}
}

func (a *Sub2API) FetchOverview(ctx context.Context) (*Overview, error) {
	resp, err := a.Client.GetJSON(ctx, a.endpoint("self", "/api/v1/user/profile"))
	if err != nil {
		if he, ok := err.(*netx.Error); ok && (he.Status == 401 || he.Status == 403) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	root, err := a.envelope(resp)
	if err != nil {
		return nil, err
	}
	user := asMap(root["data"])
	ov := a.overviewFromUser(user)
	if ov.AccountName == "" {
		ov.AccountName = ov.Email
	}
	a.Overview = ov
	return ov, nil
}

func (a *Sub2API) FetchTotals(ctx context.Context) (*Totals, error) {
	resp, err := a.Client.GetJSON(ctx, "/api/v1/usage/dashboard/stats")
	if err != nil {
		return nil, err
	}
	root, err := a.envelope(resp)
	if err != nil {
		return nil, err
	}
	stats := asMap(root["data"])
	today := asFloat(stats["today_actual_cost"])
	if today == 0 {
		today = asFloat(stats["today_cost"])
	}
	total := asFloat(stats["total_actual_cost"])
	if total == 0 {
		total = asFloat(stats["total_cost"])
	}
	now := time.Now()
	weekStart := now.AddDate(0, 0, -6)
	week, _ := a.sumTrend(ctx, weekStart, now)
	return &Totals{
		Today:        today,
		Week:         week,
		Total:        total,
		RequestCount: asInt64(stats["total_requests"]),
	}, nil
}

func (a *Sub2API) sumTrend(ctx context.Context, start, end time.Time) (float64, error) {
	path := fmt.Sprintf("/api/v1/usage/dashboard/trend?start_date=%s&end_date=%s&granularity=day",
		start.Format("2006-01-02"), end.Format("2006-01-02"))
	resp, err := a.Client.GetJSON(ctx, path)
	if err != nil {
		return 0, err
	}
	root, err := a.envelope(resp)
	if err != nil {
		return 0, err
	}
	data := asMap(root["data"])
	var sum float64
	for _, item := range asSlice(data["trend"]) {
		m := asMap(item)
		v := asFloat(m["actual_cost"])
		if v == 0 {
			v = asFloat(m["cost"])
		}
		sum += v
	}
	return sum, nil
}

func (a *Sub2API) FetchCheckin(ctx context.Context) (*CheckinStatus, error) {
	return &CheckinStatus{Enabled: false, Known: true}, nil
}

func (a *Sub2API) DoCheckin(ctx context.Context) (*CheckinResult, error) {
	return &CheckinResult{Success: false, Message: "该站点类型不支持签到"}, nil
}

func (a *Sub2API) FetchLogs(ctx context.Context, since, until int64, pageSize, maxPages int) ([]LogEntry, error) {
	if until <= 0 {
		until = time.Now().Unix()
	}
	if maxPages <= 0 {
		maxPages = 5
	}
	slices := BuildLogSlices(since, until, 7*24*3600, 60)
	var out []LogEntry
	remainingPages := maxPages
	for _, sl := range slices {
		if remainingPages <= 0 {
			break
		}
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
			return DedupLogEntries(out), err
		}
	}
	return DedupLogEntries(out), nil
}

func (a *Sub2API) FetchLogWindow(ctx context.Context, req LogWindowRequest) (*LogWindowResult, error) {
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = 100
	}
	// sub2api caps page_size at 1000; keep the short-page break meaningful.
	if pageSize > 1000 {
		pageSize = 1000
	}
	startPage := req.StartPage
	if startPage < 1 {
		startPage = 1
	}
	maxPages := req.MaxPages
	if maxPages <= 0 {
		maxPages = 5
	}
	pageDelay, backoffBase, maxWait429 := a.logTimings(req, 600*time.Millisecond)
	res := &LogWindowResult{PageSizeUsed: pageSize, NextEndTS: req.Until, NextPage: startPage}

	until := req.Until
	if until <= 0 {
		until = time.Now().Unix()
	}
	// Pad ±14h around UTC dates so any server timezone still covers [Since, Until]
	// even if a fork ignores the timezone query parameter.
	endDate := time.Unix(until, 0).UTC().Add(14 * time.Hour).Format("2006-01-02")
	startDate := ""
	if req.Since > 0 {
		startDate = time.Unix(req.Since, 0).UTC().Add(-14 * time.Hour).Format("2006-01-02")
	}
	logsBase := a.endpoint("logs", "/api/v1/usage")

	finalizeResume := func(lastCompletedPage int) {
		if res.PagesFetched == 0 {
			res.NextEndTS = req.Until
			res.NextPage = startPage
			return
		}
		if res.MinTS > 0 && req.Until > 0 &&
			time.Unix(res.MinTS, 0).UTC().Format("2006-01-02") < time.Unix(req.Until, 0).UTC().Format("2006-01-02") {
			res.NextEndTS = res.MinTS
			res.NextPage = 1
			return
		}
		res.NextEndTS = req.Until
		res.NextPage = lastCompletedPage + 1
	}

	for i := 0; i < maxPages; i++ {
		if i > 0 && pageDelay > 0 {
			if err := sleepWithContext(ctx, jitterDuration(pageDelay, 200*time.Millisecond)); err != nil {
				res.HasMore = true
				finalizeResume(startPage + i - 1)
				res.Entries = DedupLogEntries(res.Entries)
				return res, err
			}
		}
		page := startPage + i
		path := fmt.Sprintf("%s?page=%d&page_size=%d&timezone=UTC&sort_by=created_at&sort_order=desc&end_date=%s",
			logsBase, page, pageSize, url.QueryEscape(endDate))
		if startDate != "" {
			path += "&start_date=" + url.QueryEscape(startDate)
		}
		resp, decoded, err := doLogGetWithRetry(ctx, a.Client, path, backoffBase, maxWait429)
		if err != nil {
			res.HasMore = true
			finalizeResume(page - 1)
			res.Entries = DedupLogEntries(res.Entries)
			return res, err
		}
		if resp != nil && (resp.Status == 401 || resp.Status == 403) {
			res.HasMore = true
			finalizeResume(page - 1)
			res.Entries = DedupLogEntries(res.Entries)
			return res, ErrUnauthorized
		}
		root, envErr := a.envelope(decoded)
		if envErr != nil {
			res.HasMore = true
			finalizeResume(page - 1)
			res.Entries = DedupLogEntries(res.Entries)
			return res, envErr
		}

		data := asMap(root["data"])
		items := asSlice(data["items"])
		total := asInt64(data["total"])
		pages := int(asInt64(data["pages"]))
		if total > res.Total {
			res.Total = total
		}

		var pageMinTS int64
		for _, item := range items {
			m := asMap(item)
			ts := parseUnixTimeAny(m["created_at"])
			if ts > 0 {
				if pageMinTS == 0 || ts < pageMinTS {
					pageMinTS = ts
				}
				if res.MinTS == 0 || ts < res.MinTS {
					res.MinTS = ts
				}
				if res.MaxTS == 0 || ts > res.MaxTS {
					res.MaxTS = ts
				}
			}
			if req.Until > 0 && ts > req.Until {
				continue
			}
			if req.Since > 0 && ts > 0 && ts < req.Since {
				continue
			}
			ext := strings.TrimSpace(asString(m["id"]))
			rawBytes, _ := json.Marshal(m)
			reqID := strings.TrimSpace(asString(m["request_id"]))
			if ext == "" {
				if reqID != "" {
					ext = "req:" + reqID
				} else {
					ext = hashID(rawBytes)
				}
			}
			cost := asFloat(m["actual_cost"])
			if cost == 0 {
				cost = asFloat(m["total_cost"])
			}
			tokenName := strings.TrimSpace(asString(asMap(m["api_key"])["name"]))
			if tokenName == "" {
				tokenName = strings.TrimSpace(asString(m["token_name"]))
			}
			if tokenName == "" {
				tokenName = reqID
			}
			res.Entries = append(res.Entries, LogEntry{
				ExtID:            ext,
				TS:               ts,
				Model:            asString(m["model"]),
				CostSite:         cost,
				PromptTokens:     asInt64(m["input_tokens"]),
				CompletionTokens: asInt64(m["output_tokens"]),
				TokenName:        tokenName,
				RequestID:        reqID,
				RawJSON:          string(rawBytes),
			})
		}
		res.PagesFetched++

		if len(items) == 0 || len(items) < pageSize {
			res.HasMore = false
			break
		}
		if total > 0 && int64(page*pageSize) >= total {
			res.HasMore = false
			break
		}
		if pages > 0 && page >= pages {
			res.HasMore = false
			break
		}
		// Since results are sorted created_at DESC, once items fall below
		// req.Since (10s margin for timestamp rounding/jitter), stop scanning older logs.
		if req.Since > 0 && pageMinTS > 0 && pageMinTS < req.Since-10 {
			res.HasMore = false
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

func parseUnixTimeAny(v any) int64 {
	if v == nil {
		return 0
	}
	switch x := v.(type) {
	case float64, int, int64, json.Number:
		ts := asInt64(x)
		if ts > 1_000_000_000_000 {
			ts /= 1000
		}
		return ts
	default:
		return parseUnixTime(asString(v))
	}
}

func parseUnixTime(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999Z07:00", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Unix()
		}
	}
	return 0
}

const sub2apiTokensPerMillion = 1_000_000

// sub2apiMarketPrice converts sub2api's per-token USD price into the same
// "site currency / 1M tokens" unit used by new-api adapters. The model plaza
// returns raw per-token values (e.g. 3e-6 for $3/MTok), and the group rate
// multiplier is applied on top when present.
func sub2apiMarketPrice(name string, pricing map[string]any, rate float64, raw string) (PriceEntry, bool) {
	if rate <= 0 {
		rate = 1
	}
	input := asFloat(pricing["input_price"]) * sub2apiTokensPerMillion * rate
	output := asFloat(pricing["output_price"]) * sub2apiTokensPerMillion * rate
	perCall := asFloat(pricing["per_request_price"]) * rate
	if input <= 0 && perCall <= 0 {
		return PriceEntry{}, false
	}
	entry := PriceEntry{
		ModelName:    name,
		InputPrice:   input,
		OutputPrice:  output,
		PerCallPrice: perCall,
		GroupRatio:   rate,
		RawJSON:      raw,
	}
	if input > 0 {
		entry.QuotaType = 0
	} else {
		entry.QuotaType = 1
	}
	return entry, true
}

func (a *Sub2API) FetchModels(ctx context.Context) ([]PriceEntry, error) {
	resp, err := a.Client.GetJSON(ctx, a.endpoint("pricing", "/api/v1/model-plaza"))
	if err != nil {
		return nil, err
	}
	root, err := a.envelope(resp)
	if err != nil {
		return nil, err
	}
	data := asMap(root["data"])
	groups := asSlice(data["groups"])
	best := map[string]PriceEntry{}
	for _, g := range groups {
		group := asMap(g)
		rate := asFloat(group["rate_multiplier"])
		if userRate := asFloat(group["user_rate_multiplier"]); userRate > 0 {
			rate = userRate
		}
		if rate <= 0 {
			rate = 1
		}
		for _, m := range asSlice(group["models"]) {
			item := asMap(m)
			name := asString(item["name"])
			if name == "" {
				continue
			}
			pricing := asMap(item["pricing"])
			if len(pricing) == 0 {
				pricing = asMap(item["official_pricing"])
			}
			rawBytes, _ := json.Marshal(item)
			entry, ok := sub2apiMarketPrice(name, pricing, rate, string(rawBytes))
			if !ok {
				continue
			}
			prev, exists := best[name]
			if !exists {
				best[name] = entry
				continue
			}
			better := false
			switch {
			case entry.InputPrice > 0 && prev.InputPrice == 0:
				better = true
			case entry.InputPrice > 0 && prev.InputPrice > 0:
				better = entry.InputPrice < prev.InputPrice
			case entry.InputPrice == 0 && prev.InputPrice == 0:
				better = entry.PerCallPrice > 0 && (prev.PerCallPrice == 0 || entry.PerCallPrice < prev.PerCallPrice)
			}
			if better {
				best[name] = entry
			}
		}
	}
	out := make([]PriceEntry, 0, len(best))
	for _, v := range best {
		out = append(out, v)
	}
	return out, nil
}

func (a *Sub2API) ChangePassword(ctx context.Context, oldPassword, newPassword string) error {
	method := a.Rule.PasswordMethod
	if method == "" {
		method = "PUT"
	}
	resp, err := a.Client.SendJSON(ctx, method, a.endpoint("password", "/api/v1/user/password"), map[string]any{
		"old_password": oldPassword,
		"new_password": newPassword,
	})
	if err != nil {
		return err
	}
	if _, err := a.envelope(resp); err != nil {
		return err
	}
	return nil
}

var _ Adapter = (*Sub2API)(nil)
var _ LogWindowFetcher = (*Sub2API)(nil)
