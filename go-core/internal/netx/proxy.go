package netx

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ProxyEntry is one node discovered in a manual proxy list or in a
// subscription payload (plain text, base64, or a Clash style YAML list).
type ProxyEntry struct {
	Raw    string `json:"raw"`
	Scheme string `json:"scheme"`
	Name   string `json:"name,omitempty"`
	Usable bool   `json:"usable"`
	Reason string `json:"reason,omitempty"`
}

// supportedProxySchemes are the schemes the tls-client transport can dial
// directly. ss/vmess/trojan/vless need a local proxy core and are reported as
// unsupported instead of being silently dropped.
func normalizeProxyScheme(scheme string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "http", "https":
		return strings.ToLower(strings.TrimSpace(scheme)), true
	case "socks5", "socks5h":
		return "socks5", true
	case "socks4", "socks4a":
		return "socks4", true
	}
	return "", false
}

// NormalizeProxy validates a single proxy address and returns a canonical
// form. Bare host:port values are treated as http proxies.
func NormalizeProxy(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, `"'`)
	if raw == "" {
		return "", false
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	scheme, ok := normalizeProxyScheme(u.Scheme)
	if !ok {
		return "", false
	}
	u.Scheme = scheme
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	if u.Hostname() == "" || u.Port() == "" {
		return "", false
	}
	return u.String(), true
}

// IsSupportedProxy reports whether the address can be used directly.
func IsSupportedProxy(raw string) bool {
	_, ok := NormalizeProxy(raw)
	return ok
}

func looksLikeBase64Blob(s string) bool {
	if len(s) < 16 {
		return false
	}
	if strings.ContainsAny(s, " \n\r\t") || strings.Contains(s, "://") {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9',
			r == '+', r == '/', r == '-', r == '_', r == '=':
		default:
			return false
		}
	}
	return true
}

func decodeBase64Any(s string) (string, bool) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b), true
		}
	}
	return "", false
}

// DecodeSubscription expands a subscription body. Generic subscriptions are
// usually a single base64 blob of newline separated node URIs.
func DecodeSubscription(content string) string {
	c := strings.TrimSpace(content)
	if c == "" {
		return ""
	}
	if looksLikeBase64Blob(c) {
		if dec, ok := decodeBase64Any(c); ok && strings.Contains(dec, "://") {
			return dec
		}
	}
	return c
}

// ParseProxyEntry classifies one line of proxy configuration.
func ParseProxyEntry(line string) ProxyEntry {
	entry := ProxyEntry{Raw: strings.TrimSpace(line)}
	if entry.Raw == "" {
		return entry
	}
	lower := strings.ToLower(entry.Raw)
	for _, scheme := range []string{"ss://", "ssr://", "vmess://", "vless://", "trojan://",
		"hysteria://", "hysteria2://", "hy2://", "tuic://", "wireguard://", "wg://", "snell://"} {
		if strings.HasPrefix(lower, scheme) {
			entry.Scheme = strings.TrimSuffix(scheme, "://")
			entry.Reason = "需要本地代理内核（sing-box / xray）转换后才能使用"
			return entry
		}
	}
	if normalized, ok := NormalizeProxy(entry.Raw); ok {
		u, _ := url.Parse(normalized)
		entry.Raw = normalized
		entry.Scheme = u.Scheme
		entry.Usable = true
		return entry
	}
	entry.Reason = "无法识别的代理格式（支持 http / https / socks5 / socks4）"
	return entry
}

// parseClashProxyList understands the small YAML subset used by Clash
// subscriptions (proxies: - name/type/server/port/username/password).
func parseClashProxyList(content string) []ProxyEntry {
	lines := strings.Split(content, "\n")
	var out []ProxyEntry
	inProxies := false
	var cur map[string]string
	flush := func() {
		if cur == nil {
			return
		}
		typ, _ := normalizeProxyScheme(cur["type"])
		server := strings.TrimSpace(cur["server"])
		port := strings.TrimSpace(cur["port"])
		name := strings.TrimSpace(cur["name"])
		if typ != "" && server != "" && port != "" {
			host := server
			if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
				host = "[" + host + "]"
			}
			addr := typ + "://"
			if user := strings.TrimSpace(cur["username"]); user != "" {
				pass := strings.TrimSpace(cur["password"])
				if pass != "" {
					addr += url.QueryEscape(user) + ":" + url.QueryEscape(pass) + "@"
				} else {
					addr += url.QueryEscape(user) + "@"
				}
			}
			addr += host + ":" + port
			out = append(out, ProxyEntry{Raw: addr, Scheme: typ, Name: name, Usable: true})
		}
		cur = nil
	}
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "proxies:") {
			inProxies = true
			continue
		}
		if !inProxies {
			continue
		}
		if strings.HasPrefix(trimmed, "-") {
			if strings.HasPrefix(trimmed[1:], "name:") || strings.HasPrefix(strings.TrimSpace(trimmed[1:]), "name:") || len(strings.TrimSpace(trimmed[1:])) == 0 {
				flush()
				cur = map[string]string{}
				trimmed = strings.TrimSpace(trimmed[1:])
				if trimmed == "" {
					continue
				}
			} else {
				continue
			}
		}
		if cur == nil {
			continue
		}
		idx := strings.Index(trimmed, ":")
		if idx <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(trimmed[:idx]))
		value := strings.TrimSpace(trimmed[idx+1:])
		value = strings.Trim(value, `"'`)
		switch key {
		case "name", "type", "server", "port", "username", "password":
			cur[key] = value
		}
	}
	flush()
	return out
}

// ParseProxyList parses manual node lists and subscription payloads, keeping
// both supported and unsupported entries so the UI can explain what happened.
func ParseProxyList(raws ...string) []ProxyEntry {
	var out []ProxyEntry
	seen := map[string]bool{}
	for _, raw := range raws {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		text := DecodeSubscription(raw)
		if entries := parseClashProxyList(text); len(entries) > 0 {
			for _, entry := range entries {
				if entry.Raw == "" || seen[entry.Raw] {
					continue
				}
				seen[entry.Raw] = true
				out = append(out, entry)
			}
			continue
		}
		for _, line := range strings.FieldsFunc(text, func(r rune) bool {
			return r == '\n' || r == '\r' || r == ',' || r == ';'
		}) {
			entry := ParseProxyEntry(line)
			if entry.Raw == "" || seen[entry.Raw] {
				continue
			}
			seen[entry.Raw] = true
			out = append(out, entry)
		}
	}
	return out
}

// BuildProxyPool returns the directly usable proxy URLs plus counters so the
// settings UI can report "N usable / M unsupported".
func BuildProxyPool(globalProxy, nodesText, subContent string) ([]string, int, int) {
	entries := ParseProxyList(globalProxy, nodesText, subContent)
	var pool []string
	unsupported := 0
	for _, entry := range entries {
		if entry.Usable {
			pool = append(pool, entry.Raw)
			continue
		}
		unsupported++
	}
	return pool, len(pool), unsupported
}

// FetchSubscription downloads a subscription payload.
func FetchSubscription(ctx context.Context, subURL string, timeout time.Duration) (string, error) {
	subURL = strings.TrimSpace(subURL)
	if subURL == "" {
		return "", fmt.Errorf("订阅地址为空")
	}
	if !strings.HasPrefix(strings.ToLower(subURL), "http://") && !strings.HasPrefix(strings.ToLower(subURL), "https://") {
		subURL = "https://" + subURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, subURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "clash.meta/1.18.0 relayhub/1.0")
	req.Header.Set("Accept", "*/*")
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	const maxSubscriptionSize = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionSize+1))
	if err != nil {
		return "", err
	}
	if len(body) > maxSubscriptionSize {
		return "", fmt.Errorf("订阅内容超过 4 MiB 限制")
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("订阅拉取失败 HTTP %d", resp.StatusCode)
	}
	return string(body), nil
}

// PickProxy selects one proxy for a site deterministically, so a site keeps a
// stable exit IP across syncs while different sites spread over the pool.
func PickProxy(pool []string, siteID int64) string {
	if len(pool) == 0 {
		return ""
	}
	if siteID <= 0 {
		return pool[0]
	}
	idx := int(siteID % int64(len(pool)))
	return pool[idx]
}
