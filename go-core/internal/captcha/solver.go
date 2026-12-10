package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrNotConfigured = errors.New("未配置验证码服务")

// Solver solves Cloudflare Turnstile through a third-party CAPTCHA service.
// Both providers are optional; when not configured the caller should fall back
// to manual Cookie / Access Token import.
type Solver struct {
	Provider     string
	BaseURL      string
	APIKey       string
	Timeout      time.Duration
	PollInterval time.Duration
	Client       *http.Client
}

func New(provider, baseURL, apiKey string, timeout time.Duration) *Solver {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	return &Solver{
		Provider:     provider,
		BaseURL:      strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIKey:       strings.TrimSpace(apiKey),
		Timeout:      timeout,
		PollInterval: 2 * time.Second,
		Client:       &http.Client{Timeout: 30 * time.Second},
	}
}

func (s *Solver) Configured() bool {
	if s == nil {
		return false
	}
	switch s.Provider {
	case "2captcha", "capsolver":
		return s.APIKey != ""
	case "cfsolve":
		return CfsolveAvailable()
	case "":
		// 未指定 provider 时，只要仓库内自带的 cfsolve 可用就自动启用
		return CfsolveAvailable()
	}
	return false
}

func (s *Solver) SolveTurnstile(ctx context.Context, pageURL, siteKey string) (string, error) {
	if !s.Configured() {
		return "", ErrNotConfigured
	}
	if strings.TrimSpace(siteKey) == "" && s.Provider != "cfsolve" && s.Provider != "" {
		return "", errors.New("站点未提供 Turnstile sitekey")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	switch s.Provider {
	case "2captcha":
		return s.solveTwoCaptcha(ctx, pageURL, siteKey)
	case "capsolver":
		return s.solveCapSolver(ctx, pageURL, siteKey)
	case "cfsolve", "":
		return s.solveCfsolve(ctx, pageURL, siteKey)
	default:
		return "", ErrNotConfigured
	}
}

func (s *Solver) solveTwoCaptcha(ctx context.Context, pageURL, siteKey string) (string, error) {
	base := s.BaseURL
	if base == "" {
		base = "https://2captcha.com"
	}
	form := url.Values{
		"key":     {s.APIKey},
		"method":  {"turnstile"},
		"sitekey": {siteKey},
		"pageurl": {pageURL},
		"json":    {"1"},
	}
	var created struct {
		Status  int    `json:"status"`
		Request string `json:"request"`
	}
	if err := s.postForm(ctx, base+"/in.php", form, &created); err != nil {
		return "", fmt.Errorf("2captcha 创建任务失败: %w", err)
	}
	if created.Status != 1 || created.Request == "" {
		return "", fmt.Errorf("2captcha 创建任务失败: %s", created.Request)
	}
	taskID := created.Request
	poll := s.PollInterval
	if poll <= 0 {
		poll = 5 * time.Second
	}
	for {
		if err := sleepCtx(ctx, poll); err != nil {
			return "", err
		}
		q := url.Values{
			"key":    {s.APIKey},
			"action": {"get"},
			"id":     {taskID},
			"json":   {"1"},
		}
		var result struct {
			Status  int    `json:"status"`
			Request string `json:"request"`
		}
		if err := s.getJSON(ctx, base+"/res.php?"+q.Encode(), &result); err != nil {
			return "", fmt.Errorf("2captcha 查询任务失败: %w", err)
		}
		if result.Status == 1 && result.Request != "" {
			return result.Request, nil
		}
		if strings.Contains(strings.ToUpper(result.Request), "NOT_READY") {
			continue
		}
		if result.Request != "" && !strings.Contains(strings.ToUpper(result.Request), "NOT_READY") {
			return "", fmt.Errorf("2captcha 解题失败: %s", result.Request)
		}
	}
}

func (s *Solver) solveCapSolver(ctx context.Context, pageURL, siteKey string) (string, error) {
	base := s.BaseURL
	if base == "" {
		base = "https://api.capsolver.com"
	}
	create := map[string]any{
		"clientKey": s.APIKey,
		"task": map[string]any{
			"type":       "AntiTurnstileTaskProxyLess",
			"websiteURL": pageURL,
			"websiteKey": siteKey,
		},
	}
	var created struct {
		ErrorID          int    `json:"errorId"`
		ErrorDescription string `json:"errorDescription"`
		TaskID           string `json:"taskId"`
	}
	if err := s.postJSON(ctx, base+"/createTask", create, &created); err != nil {
		return "", fmt.Errorf("capsolver 创建任务失败: %w", err)
	}
	if created.ErrorID != 0 || created.TaskID == "" {
		return "", fmt.Errorf("capsolver 创建任务失败: %s", created.ErrorDescription)
	}
	poll := s.PollInterval
	if poll <= 0 {
		poll = 3 * time.Second
	}
	for {
		if err := sleepCtx(ctx, poll); err != nil {
			return "", err
		}
		payload := map[string]any{"clientKey": s.APIKey, "taskId": created.TaskID}
		var result struct {
			ErrorID          int    `json:"errorId"`
			ErrorDescription string `json:"errorDescription"`
			Status           string `json:"status"`
			Solution         struct {
				Token string `json:"token"`
			} `json:"solution"`
		}
		if err := s.postJSON(ctx, base+"/getTaskResult", payload, &result); err != nil {
			return "", fmt.Errorf("capsolver 查询任务失败: %w", err)
		}
		if result.ErrorID != 0 {
			return "", fmt.Errorf("capsolver 解题失败: %s", result.ErrorDescription)
		}
		if result.Status == "ready" && result.Solution.Token != "" {
			return result.Solution.Token, nil
		}
		if result.Status == "processing" {
			continue
		}
	}
}

func (s *Solver) postForm(ctx context.Context, endpoint string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return s.doJSON(req, out)
}

func (s *Solver) postJSON(ctx context.Context, endpoint string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return s.doJSON(req, out)
}

func (s *Solver) getJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	return s.doJSON(req, out)
}

func (s *Solver) doJSON(req *http.Request, out any) error {
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("返回格式错误: %s", strings.TrimSpace(string(body)))
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
