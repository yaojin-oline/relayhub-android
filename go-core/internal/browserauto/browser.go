package browserauto

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
)

type Cookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	Secure   bool
	HTTPOnly bool
}

type Result struct {
	Token   string
	Cookies []Cookie
}

var ErrBrowserNotFound = errors.New("未找到可用的 Chrome / Edge 浏览器")

// Limit concurrent browser processes: batch logins can otherwise spawn many
// Edge/Chrome instances at once.
var browserSlots = make(chan struct{}, 2)

var cleanupOnce sync.Once

func cleanupStaleProfiles() {
	cleanupOnce.Do(func() {
		entries, err := os.ReadDir(os.TempDir())
		if err != nil {
			return
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), "relayhub-browser-") {
				continue
			}
			info, err := entry.Info()
			if err != nil || time.Since(info.ModTime()) < time.Hour {
				continue
			}
			removeDir(filepath.Join(os.TempDir(), entry.Name()))
		}
	})
}

func removeDir(path string) {
	for i := 0; i < 3; i++ {
		if err := os.RemoveAll(path); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func acquireSlot(ctx context.Context) error {
	select {
	case browserSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var browserCandidates = map[string][]string{
	"windows": {
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
	},
	"darwin": {
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	},
	"linux": {
		"/usr/bin/google-chrome",
		"/usr/bin/google-chrome-stable",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/microsoft-edge",
	},
}

// DetectBrowser returns the first usable Chrome/Edge binary.
func DetectBrowser() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("RELAYHUB_BROWSER")); custom != "" {
		if info, err := os.Stat(custom); err == nil && !info.IsDir() {
			return custom, nil
		}
		return "", fmt.Errorf("%w: RELAYHUB_BROWSER=%s", ErrBrowserNotFound, custom)
	}
	candidates := append([]string{}, browserCandidates[runtime.GOOS]...)
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local != "" {
			candidates = append(candidates,
				filepath.Join(local, `Google\Chrome\Application\chrome.exe`),
				filepath.Join(local, `Microsoft\Edge\Application\msedge.exe`),
			)
		}
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "msedge"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", ErrBrowserNotFound
}

type session struct {
	browser *rod.Browser
	page    *rod.Page
	cleanup func()
}

func (s *session) close() {
	if s == nil {
		return
	}
	if s.browser != nil {
		_ = s.browser.Close()
	}
	if s.cleanup != nil {
		s.cleanup()
	}
}

func openPage(ctx context.Context, timeout time.Duration, proxy string) (*session, error) {
	cleanupStaleProfiles()
	if err := acquireSlot(ctx); err != nil {
		return nil, err
	}
	browserPath, err := DetectBrowser()
	if err != nil {
		<-browserSlots
		return nil, err
	}
	dataDir, err := os.MkdirTemp("", "relayhub-browser-")
	if err != nil {
		<-browserSlots
		return nil, err
	}
	l := launcher.New().
		Bin(browserPath).
		UserDataDir(dataDir).
		HeadlessNew(true).
		NoSandbox(true).
		Set("no-first-run", "").
		Set("no-default-browser-check", "").
		Set("disable-blink-features", "AutomationControlled").
		Set("disable-background-networking", "").
		Set("disable-component-update", "").
		Set("disable-default-apps", "").
		Set("disable-extensions", "").
		Set("disable-sync", "").
		Set("metrics-recording-only", "").
		Set("mute-audio", "").
		Set("window-size", "1280,900").
		Set("lang", "zh-CN")
	if strings.TrimSpace(proxy) != "" {
		l = l.Proxy(strings.TrimSpace(proxy))
	}
	controlURL, err := l.Launch()
	if err != nil {
		l.Kill()
		removeDir(dataDir)
		<-browserSlots
		return nil, fmt.Errorf("启动浏览器失败: %w", err)
	}
	cleanup := func() {
		l.Kill()
		removeDir(dataDir)
		<-browserSlots
	}
	browser := rod.New().ControlURL(controlURL).Context(ctx)
	if err := browser.Connect(); err != nil {
		cleanup()
		return nil, fmt.Errorf("连接浏览器失败: %w", err)
	}
	page, err := stealth.Page(browser)
	if err != nil {
		_ = browser.Close()
		cleanup()
		return nil, fmt.Errorf("创建浏览器页面失败: %w", err)
	}
	page = page.Context(ctx).Timeout(timeout)
	return &session{browser: browser, page: page, cleanup: cleanup}, nil
}

// SolveTurnstile opens the login page in a stealth headless browser, waits for
// the Turnstile widget to return a token, and returns the token plus cookies so
// the HTTP client can reuse the cf_clearance session.
func SolveTurnstile(ctx context.Context, pageURL, siteKey string, timeout time.Duration, proxy string) (*Result, error) {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	if siteKey == "" {
		return nil, errors.New("站点未提供 Turnstile sitekey")
	}
	sess, err := openPage(ctx, timeout, proxy)
	if err != nil {
		return nil, err
	}
	defer sess.close()
	if err := sess.page.Navigate(pageURL); err != nil {
		return nil, fmt.Errorf("打开登录页失败: %w", err)
	}
	_ = sess.page.WaitLoad()

	start := time.Now()
	deadline := start.Add(timeout)
	clicked := false
	seenWidget := false
	for time.Now().Before(deadline) {
		if token := readToken(sess.page); token != "" {
			return &Result{Token: token, Cookies: readCookies(sess.browser)}, nil
		}
		if hasTurnstileWidget(sess.page) {
			seenWidget = true
		} else if !seenWidget && time.Since(start) > 10*time.Second {
			return nil, errors.New("页面未发现 Turnstile 组件，已停止等待")
		}
		if !clicked && time.Since(start) > 6*time.Second {
			clicked = true
			clickTurnstile(sess.page)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return nil, errors.New("浏览器已打开登录页，但 Turnstile 在超时前没有返回 token")
}

// SolveCloudflare loads a page, waits for the "Just a moment" challenge to
// clear, and returns the cookies. It is used as an automatic fallback when
// FlareSolverr is not running.
func SolveCloudflare(ctx context.Context, pageURL string, timeout time.Duration, proxy string) ([]Cookie, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	sess, err := openPage(ctx, timeout, proxy)
	if err != nil {
		return nil, err
	}
	defer sess.close()
	if err := sess.page.Navigate(pageURL); err != nil {
		return nil, fmt.Errorf("打开页面失败: %w", err)
	}
	_ = sess.page.WaitLoad()
	start := time.Now()
	for time.Now().Before(start.Add(timeout)) {
		challenge, _ := sess.page.Eval(`() => {
			const text = (document.body && document.body.innerText || '').toLowerCase();
			const title = (document.title || '').toLowerCase();
			return text.includes('just a moment') || text.includes('checking your browser') ||
				text.includes('enable javascript and cookies') || title.includes('just a moment');
		}`)
		if challenge == nil || !challenge.Value.Bool() {
			cookies := readCookies(sess.browser)
			if len(cookies) > 0 {
				return cookies, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(700 * time.Millisecond):
		}
	}
	cookies := readCookies(sess.browser)
	if len(cookies) > 0 {
		return cookies, nil
	}
	return nil, errors.New("Cloudflare 验证未在超时前通过")
}

func hasTurnstileWidget(page *rod.Page) bool {
	obj, err := page.Eval(`() => !!document.querySelector('.cf-turnstile, iframe[src*="challenges.cloudflare.com"], input[name="cf-turnstile-response"]')`)
	if err != nil || obj == nil {
		return false
	}
	return obj.Value.Bool()
}

const tokenJS = `() => {
  const names = ['cf-turnstile-response', 'turnstile', 'turnstile_token'];
  for (const name of names) {
    const el = document.querySelector('[name="' + name + '"]');
    if (el && el.value) return String(el.value);
  }
  try {
    if (window.turnstile && typeof window.turnstile.getResponse === 'function') {
      const value = window.turnstile.getResponse();
      if (value) return String(value);
    }
  } catch (e) {}
  return '';
}`

func readToken(page *rod.Page) string {
	obj, err := page.Eval(tokenJS)
	if err != nil || obj == nil {
		return ""
	}
	return strings.TrimSpace(obj.Value.Str())
}

func clickTurnstile(page *rod.Page) {
	elements, err := page.Elements("iframe")
	if err != nil {
		return
	}
	for _, el := range elements {
		src, _ := el.Attribute("src")
		if src == nil || !strings.Contains(*src, "challenges.cloudflare.com") {
			continue
		}
		frame, err := el.Frame()
		if err != nil {
			continue
		}
		for _, selector := range []string{"input[type=checkbox]", "#challenge-stage input", "label"} {
			target, err := frame.Element(selector)
			if err != nil || target == nil {
				continue
			}
			_ = target.Click(proto.InputMouseButtonLeft, 1)
			return
		}
	}
}

func readCookies(browser *rod.Browser) []Cookie {
	raw, err := browser.GetCookies()
	if err != nil {
		return nil
	}
	out := make([]Cookie, 0, len(raw))
	for _, c := range raw {
		if c == nil {
			continue
		}
		out = append(out, Cookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path,
			Secure: c.Secure, HTTPOnly: c.HTTPOnly,
		})
	}
	return out
}
