package netx

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"

	"relayhub/internal/browserauto"
	"relayhub/internal/model"
)

const defaultUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var cfMarkers = []string{
	"cf-chl",
	"challenge-platform",
	"__cf_chl",
	"cf_chl_opt",
	"cf_chl_",
	"cf-wrapper",
	"cf-error-details",
	"cf-error-override",
	"cf-please-wait",
	"Just a moment",
	"Attention Required! | Cloudflare",
	"Checking your browser",
	"Enable JavaScript and cookies to continue",
	"Verifying you are human",
	"needs to review the security of your connection",
}

type Error struct {
	Message    string
	Status     int
	URL        string
	Body       string
	RetryAfter time.Duration
	Cause      error
}

func (e *Error) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

func (e *Error) IsRateLimited() bool {
	return e != nil && e.Status == http.StatusTooManyRequests
}

func ParseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		if secs > int64((time.Duration(1<<63-1))/time.Second) {
			return time.Duration(1<<63 - 1)
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := time.Until(t)
		if d > 0 {
			return d
		}
	}
	return 0
}

type ChallengeError struct{ Err *Error }

func (e *ChallengeError) Error() string { return e.Err.Message }
func (e *ChallengeError) Unwrap() error { return e.Err }

type Response struct {
	Status int
	Header http.Header
	Body   []byte
	URL    string
}

func (r *Response) JSON() (any, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

type CookieState struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	Secure   bool   `json:"secure"`
	HTTPOnly bool   `json:"http_only"`
}

type SessionState struct {
	Cookies     []CookieState `json:"cookies"`
	AccessToken string        `json:"access_token"`
}

type Client struct {
	http     tlsclient.HttpClient
	jar      tlsclient.CookieJar
	base     *url.URL
	settings model.Settings
	host     string
	proxy    string
	mu       sync.Mutex
	headers  http.Header
}

// New builds a fingerprinted HTTP client. An optional proxy argument overrides
// the global settings proxy: pass "" to force a direct connection for a site
// that opted out of proxying, or omit it entirely to inherit settings.Proxy.
func New(baseURL string, settings model.Settings, proxyOverride ...string) (*Client, error) {
	normalized, err := NormalizeBase(baseURL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return nil, err
	}
	effectiveProxy := strings.TrimSpace(settings.Proxy)
	if len(proxyOverride) > 0 {
		effectiveProxy = strings.TrimSpace(proxyOverride[0])
	}
	if effectiveProxy != "" {
		if normalizedProxy, ok := NormalizeProxy(effectiveProxy); ok {
			effectiveProxy = normalizedProxy
		} else {
			effectiveProxy = ""
		}
	}
	profile := profileByName(settings.CFImpersonate)
	jar := tlsclient.NewCookieJar()
	opts := []tlsclient.HttpClientOption{
		tlsclient.WithClientProfile(profile),
		tlsclient.WithTimeoutSeconds(settings.RequestTimeout),
		tlsclient.WithCookieJar(jar),
	}
	if !settings.VerifyTLS {
		opts = append(opts, tlsclient.WithInsecureSkipVerify())
	}
	if effectiveProxy != "" {
		opts = append(opts, tlsclient.WithProxyUrl(effectiveProxy))
	}
	hc, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(), opts...)
	if err != nil {
		return nil, err
	}
	c := &Client{
		http:     hc,
		jar:      jar,
		base:     u,
		settings: settings,
		host:     u.Hostname(),
		proxy:    effectiveProxy,
		headers:  http.Header{},
	}
	c.headers.Set("User-Agent", uaForProfile(settings.CFImpersonate))
	c.headers.Set("Accept", "application/json, text/plain, */*")
	c.headers.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	c.headers.Set("Referer", normalized+"/")
	c.headers.Set("Origin", u.Scheme+"://"+u.Host)
	return c, nil
}

func profileByName(name string) profiles.ClientProfile {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "chrome_120":
		return profiles.Chrome_120
	case "chrome_133":
		return profiles.Chrome_133
	case "chrome_124":
		return profiles.Chrome_124
	case "chrome_131":
		return profiles.Chrome_131
	default:
		return profiles.Chrome_131
	}
}

func uaForProfile(name string) string {
	version := "131"
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "chrome_120":
		version = "120"
	case "chrome_133":
		version = "133"
	case "chrome_124":
		version = "124"
	}
	return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + version + ".0.0.0 Safari/537.36"
}

func NormalizeBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("站点地址为空")
	}
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", errors.New("站点地址格式不正确")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func (c *Client) BaseURL() string { return c.base.String() }
func (c *Client) Host() string    { return c.host }

func (c *Client) URL(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return strings.TrimRight(c.base.String(), "/") + path
}

func (c *Client) Close() {
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
}

func (c *Client) SetBearer(token, tokenType string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	if strings.HasPrefix(strings.ToLower(token), "bearer ") {
		token = strings.TrimSpace(token[7:])
		if token == "" {
			return
		}
	}
	if tokenType == "" {
		tokenType = "Bearer"
	}
	c.mu.Lock()
	c.headers.Set("Authorization", tokenType+" "+token)
	c.mu.Unlock()
}

func (c *Client) SetHeader(key, value string) {
	c.mu.Lock()
	c.headers.Set(key, value)
	c.mu.Unlock()
}

func (c *Client) DelHeader(key string) {
	c.mu.Lock()
	c.headers.Del(key)
	c.mu.Unlock()
}

func (c *Client) Do(ctx context.Context, method, path string, body []byte, contentType string) (*Response, error) {
	attempts := 0
	for {
		attempts++
		resp, err := c.doOnce(ctx, method, path, body, contentType)
		if err != nil {
			return nil, err
		}
		if isChallenge(resp.Status, resp.Body) {
			if attempts <= 2 {
				solveURL := c.URL(path)
				if !strings.EqualFold(method, http.MethodGet) {
					// Cloudflare clearance is attached to the site origin; a POST
					// endpoint often rejects GET, so warm the clearance on the root.
					solveURL = strings.TrimRight(c.base.String(), "/") + "/"
				}
				if c.solveChallenge(ctx, solveURL) {
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(400 * time.Millisecond):
					}
					continue
				}
			}
			return nil, &ChallengeError{Err: &Error{
				Message: "站点触发了 Cloudflare / 人机验证，自动浏览器验证未通过；请确认已安装 Chrome/Edge，或导入浏览器 Cookie。",
				Status:  resp.Status,
				URL:     resp.URL,
				Body:    truncate(string(resp.Body), 500),
			}}
		}
		return resp, nil
	}
}

type RequestCounter struct {
	Total atomic.Int64
}

type reqCounterCtxKey struct{}

// WithRequestCounter attaches a counter to ctx so all Client HTTP calls under
// that context increment Total.
func WithRequestCounter(ctx context.Context, counter *RequestCounter) context.Context {
	if counter == nil {
		return ctx
	}
	return context.WithValue(ctx, reqCounterCtxKey{}, counter)
}

func RequestCounterFromContext(ctx context.Context) *RequestCounter {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(reqCounterCtxKey{}).(*RequestCounter)
	return c
}

func (c *Client) doOnce(ctx context.Context, method, path string, body []byte, contentType string) (*Response, error) {
	if counter := RequestCounterFromContext(ctx); counter != nil {
		counter.Total.Add(1)
	}
	target := c.URL(path)
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := fhttp.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	for k, values := range c.headers {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	c.mu.Unlock()
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &Error{Message: "请求失败: " + err.Error(), URL: target, Cause: err}
	}
	defer resp.Body.Close()
	const maxResponseSize = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, &Error{Message: "读取响应失败: " + err.Error(), URL: target, Cause: err}
	}
	if len(data) > maxResponseSize {
		return nil, &Error{Message: "响应体超过 32 MiB 限制", URL: target, Status: resp.StatusCode}
	}
	header := http.Header{}
	for k, values := range resp.Header {
		for _, v := range values {
			header.Add(k, v)
		}
	}
	return &Response{Status: resp.StatusCode, Header: header, Body: data, URL: target}, nil
}

func (c *Client) Get(ctx context.Context, path string) (*Response, error) {
	return c.Do(ctx, http.MethodGet, path, nil, "")
}

func (c *Client) GetJSON(ctx context.Context, path string) (any, error) {
	resp, err := c.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	return decodeJSON(resp)
}

// GetJSONResponse fetches a JSON endpoint and preserves HTTP status/Retry-After
// errors even when 429/5xx responses carry a JSON payload.
func (c *Client) GetJSONResponse(ctx context.Context, path string) (*Response, any, error) {
	resp, err := c.Get(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	v, decErr := resp.JSON()
	if resp.Status == http.StatusTooManyRequests {
		retryAfter := ParseRetryAfter(resp.Header.Get("Retry-After"))
		msg := "请求过于频繁，已被限流"
		if m, ok := v.(map[string]any); ok {
			if s, _ := m["message"].(string); s != "" {
				msg = s
			}
		}
		return resp, v, &Error{
			Message:    msg,
			Status:     resp.Status,
			URL:        resp.URL,
			Body:       truncate(string(resp.Body), 300),
			RetryAfter: retryAfter,
		}
	}
	if resp.Status >= 500 {
		snippet := truncate(string(resp.Body), 300)
		return resp, v, &Error{
			Message: fmt.Sprintf("服务端错误 HTTP %d: %s", resp.Status, snippet),
			Status:  resp.Status,
			URL:     resp.URL,
			Body:    snippet,
		}
	}
	if resp.Status >= 400 {
		msg := fmt.Sprintf("HTTP %d", resp.Status)
		if root, ok := v.(map[string]any); ok {
			for _, key := range []string{"message", "error", "detail"} {
				if text, ok := root[key].(string); ok && strings.TrimSpace(text) != "" {
					msg = text
					break
				}
			}
		}
		return resp, v, &Error{
			Message:    msg,
			Status:     resp.Status,
			URL:        resp.URL,
			Body:       truncate(string(resp.Body), 300),
			RetryAfter: ParseRetryAfter(resp.Header.Get("Retry-After")),
		}
	}
	if decErr != nil {
		snippet := truncate(string(resp.Body), 300)
		if resp.Status >= 400 {
			return resp, nil, &Error{Message: fmt.Sprintf("HTTP %d: %s", resp.Status, snippet), Status: resp.Status, URL: resp.URL, Body: snippet}
		}
		return resp, nil, &Error{Message: "接口返回的不是 JSON: " + snippet, Status: resp.Status, URL: resp.URL}
	}
	return resp, v, nil
}

func (c *Client) PostJSON(ctx context.Context, path string, payload any) (any, error) {
	return c.sendJSON(ctx, http.MethodPost, path, payload)
}

func (c *Client) PutJSON(ctx context.Context, path string, payload any) (any, error) {
	return c.sendJSON(ctx, http.MethodPut, path, payload)
}

func (c *Client) SendJSON(ctx context.Context, method, path string, payload any) (any, error) {
	if strings.EqualFold(method, http.MethodGet) || method == "" {
		return c.GetJSON(ctx, path)
	}
	return c.sendJSON(ctx, strings.ToUpper(method), path, payload)
}

func (c *Client) sendJSON(ctx context.Context, method, path string, payload any) (any, error) {
	var body []byte
	if payload != nil {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	resp, err := c.Do(ctx, method, path, body, "application/json")
	if err != nil {
		return nil, err
	}
	return decodeJSON(resp)
}

func decodeJSON(resp *Response) (any, error) {
	v, err := resp.JSON()
	if resp.Status >= 400 {
		msg := fmt.Sprintf("HTTP %d", resp.Status)
		if root, ok := v.(map[string]any); ok {
			for _, key := range []string{"message", "error", "detail"} {
				if text, ok := root[key].(string); ok && strings.TrimSpace(text) != "" {
					msg = text
					break
				}
			}
		}
		return nil, &Error{
			Message:    msg,
			Status:     resp.Status,
			URL:        resp.URL,
			Body:       truncate(string(resp.Body), 300),
			RetryAfter: ParseRetryAfter(resp.Header.Get("Retry-After")),
			Cause:      err,
		}
	}
	if err != nil {
		snippet := truncate(string(resp.Body), 300)
		if resp.Status >= 400 {
			return nil, &Error{Message: fmt.Sprintf("HTTP %d: %s", resp.Status, snippet), Status: resp.Status, URL: resp.URL, Body: snippet}
		}
		return nil, &Error{Message: "接口返回的不是 JSON: " + snippet, Status: resp.Status, URL: resp.URL}
	}
	return v, nil
}

func isChallenge(status int, body []byte) bool {
	if status != 403 && status != 429 && status != 503 && status != 520 && status != 521 && status != 522 && status != 524 && status != 200 {
		return false
	}
	sample := string(body)
	if len(sample) > 30000 {
		sample = sample[:30000]
	}
	for _, marker := range cfMarkers {
		if strings.Contains(sample, marker) {
			return true
		}
	}
	return false
}

type flareSolverrResponse struct {
	Status   string `json:"status"`
	Message  string `json:"message"`
	Solution struct {
		URL     string `json:"url"`
		Status  int    `json:"status"`
		Cookies []struct {
			Name   string `json:"name"`
			Value  string `json:"value"`
			Domain string `json:"domain"`
			Path   string `json:"path"`
		} `json:"cookies"`
		UserAgent string `json:"userAgent"`
	} `json:"solution"`
}

// EnsureClearance proactively passes a Cloudflare challenge for the given
// warm-up URL and installs the resulting cookies (cf_clearance and friends) on
// this client. Callers use it before authenticated POSTs such as check-in so
// the clearance obtained while logging in is reused instead of triggering a
// second interactive challenge.
func (c *Client) EnsureClearance(ctx context.Context, warmURL string) bool {
	if strings.TrimSpace(warmURL) == "" {
		warmURL = strings.TrimRight(c.base.String(), "/") + "/"
	}
	if c.HasClearance() {
		return true
	}
	if resp, err := c.doOnce(ctx, http.MethodGet, warmURL, nil, ""); err == nil {
		if !isChallenge(resp.Status, resp.Body) {
			return true
		}
	}
	return c.solveChallenge(ctx, warmURL)
}

// ForceClearance runs the interactive solver even when a warm-up page renders
// normally; used after an API endpoint answered with a challenge.
func (c *Client) ForceClearance(ctx context.Context, warmURL string) bool {
	if strings.TrimSpace(warmURL) == "" {
		warmURL = strings.TrimRight(c.base.String(), "/") + "/"
	}
	return c.solveChallenge(ctx, warmURL)
}

// HasClearance reports whether a Cloudflare clearance cookie is present.
func (c *Client) HasClearance() bool {
	if c.jar == nil {
		return false
	}
	for _, cookies := range c.jar.GetAllCookies() {
		for _, ck := range cookies {
			if strings.HasPrefix(strings.ToLower(ck.Name), "cf_clearance") {
				return true
			}
		}
	}
	return false
}

func (c *Client) solveChallenge(ctx context.Context, target string) bool {
	if c.solveWithFlareSolverr(ctx, target) {
		return true
	}
	// No FlareSolverr (or it failed): use the same built-in stealth browser
	// path as Turnstile. This is automatic and needs no user configuration.
	timeout := 30 * time.Second
	if c.settings.CaptchaTimeout > 0 {
		timeout = time.Duration(c.settings.CaptchaTimeout) * time.Second
	}
	cookies, err := browserauto.SolveCloudflare(ctx, target, timeout, c.proxy)
	if err != nil || len(cookies) == 0 {
		return false
	}
	states := make([]CookieState, 0, len(cookies))
	for _, ck := range cookies {
		states = append(states, CookieState{
			Name: ck.Name, Value: ck.Value, Domain: ck.Domain, Path: ck.Path,
			Secure: ck.Secure, HTTPOnly: ck.HTTPOnly,
		})
	}
	c.SetCookies(states)
	return true
}

func (c *Client) solveWithFlareSolverr(ctx context.Context, target string) bool {
	solver := strings.TrimSpace(c.settings.FlareSolverrURL)
	if solver == "" {
		return false
	}
	if !strings.HasSuffix(solver, "/v1") {
		solver = strings.TrimRight(solver, "/") + "/v1"
	}
	payload, _ := json.Marshal(map[string]any{
		"cmd":        "request.get",
		"url":        target,
		"maxTimeout": 60000,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, solver, bytes.NewReader(payload))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var parsed flareSolverrResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || parsed.Status != "ok" {
		return false
	}
	if parsed.Solution.UserAgent != "" {
		c.SetHeader("User-Agent", parsed.Solution.UserAgent)
	}
	for _, cookie := range parsed.Solution.Cookies {
		domain := cookie.Domain
		if domain == "" {
			domain = c.host
		}
		path := cookie.Path
		if path == "" {
			path = "/"
		}
		ck := &fhttp.Cookie{Name: cookie.Name, Value: cookie.Value, Domain: domain, Path: path}
		u, err := url.Parse(c.base.Scheme + "://" + strings.TrimPrefix(domain, ".") + path)
		if err == nil {
			c.http.SetCookies(u, []*fhttp.Cookie{ck})
		}
	}
	return true
}

func (c *Client) ExportSession() (string, error) {
	state := SessionState{}
	if c.jar != nil {
		for domain, cookies := range c.jar.GetAllCookies() {
			for _, ck := range cookies {
				state.Cookies = append(state.Cookies, CookieState{
					Name: ck.Name, Value: ck.Value, Domain: domain, Path: ck.Path,
					Secure: ck.Secure, HTTPOnly: ck.HttpOnly,
				})
			}
		}
	}
	c.mu.Lock()
	if auth := c.headers.Get("Authorization"); auth != "" {
		state.AccessToken = auth
	}
	c.mu.Unlock()
	b, err := json.Marshal(state)
	return string(b), err
}

// SetCookies installs cookies obtained by the automatic browser solver.
func (c *Client) SetCookies(cookies []CookieState) {
	for _, ck := range cookies {
		if ck.Name == "" {
			continue
		}
		domain := ck.Domain
		if domain == "" {
			domain = c.host
		}
		path := ck.Path
		if path == "" {
			path = "/"
		}
		u, err := url.Parse(c.base.Scheme + "://" + strings.TrimPrefix(domain, ".") + path)
		if err != nil {
			continue
		}
		c.http.SetCookies(u, []*fhttp.Cookie{{
			Name: ck.Name, Value: ck.Value, Domain: domain, Path: path,
			Secure: ck.Secure, HttpOnly: ck.HTTPOnly,
		}})
	}
}

func (c *Client) ImportSession(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	var state SessionState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return
	}
	c.SetCookies(state.Cookies)
	if state.AccessToken != "" {
		c.SetHeader("Authorization", state.AccessToken)
	}
}

// ImportSessionCookies restores only cookies (e.g. cf_clearance) from a
// serialized session without installing any stale Authorization header.
func (c *Client) ImportSessionCookies(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	var state SessionState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return
	}
	c.SetCookies(state.Cookies)
}

func (c *Client) ImportCookieString(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err == nil {
			var cookies []*fhttp.Cookie
			for k, v := range m {
				cookies = append(cookies, &fhttp.Cookie{Name: k, Value: v, Domain: c.host, Path: "/"})
			}
			c.http.SetCookies(c.base, cookies)
			return
		}
	}
	var cookies []*fhttp.Cookie
	for _, part := range strings.Split(raw, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 || kv[0] == "" {
			continue
		}
		cookies = append(cookies, &fhttp.Cookie{Name: strings.TrimSpace(kv[0]), Value: strings.TrimSpace(kv[1]), Domain: c.host, Path: "/"})
	}
	if len(cookies) > 0 {
		c.http.SetCookies(c.base, cookies)
	}
}

func (c *Client) FetchBranding(ctx context.Context) (string, string) {
	name, avatar := "", ""
	resp, err := c.Get(ctx, "/")
	html := ""
	if err == nil {
		html = string(resp.Body)
		if m := regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`).FindStringSubmatch(html); len(m) > 1 {
			name = strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(m[1], " "))
		}
	}
	var candidates []string
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(?is)<link[^>]+rel=["'][^"']*icon[^"']*["'][^>]*href=["']([^"']+)["']`),
		regexp.MustCompile(`(?is)<link[^>]+href=["']([^"']+)["'][^>]*rel=["'][^"']*icon[^"']*["']`),
	}
	for _, re := range patterns {
		if m := re.FindStringSubmatch(html); len(m) > 1 {
			candidates = append(candidates, m[1])
			break
		}
	}
	candidates = append(candidates, "/favicon.ico", "/logo.png", "/logo.svg")
	for _, candidate := range candidates {
		if avatar != "" {
			break
		}
		avatar = c.FetchImage(ctx, candidate)
	}
	return name, avatar
}

func (c *Client) FetchImage(ctx context.Context, candidate string) string {
	if candidate == "" {
		return ""
	}
	target := candidate
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		base := c.base.Scheme + "://" + c.base.Host
		if strings.HasPrefix(target, "/") {
			target = base + target
		} else {
			target = base + "/" + target
		}
	}
	resp, err := c.Get(ctx, target)
	if err != nil || resp.Status >= 400 || len(resp.Body) == 0 || len(resp.Body) > 300_000 {
		return ""
	}
	ctype := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if !strings.HasPrefix(ctype, "image/") {
		ext := ""
		if i := strings.LastIndex(target, "."); i >= 0 {
			ext = strings.ToLower(target[i:])
		}
		ctype = mime.TypeByExtension(ext)
		if !strings.HasPrefix(ctype, "image/") {
			return ""
		}
	}
	return "data:" + ctype + ";base64," + base64.StdEncoding.EncodeToString(resp.Body)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
