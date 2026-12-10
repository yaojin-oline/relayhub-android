package captcha

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// 上传后替换为真实 GitHub 用户名
	CfsolveRepository          = "YOUR_GITHUB_NAME/cfsolve"
	cfsolveMaxSize       int64 = 200 << 20
	cfsolveTotalTimeout        = 5 * time.Minute
	cfsolveMetadataLimit int64 = 2 << 20
)

// Only these compiled prefixes can be used. Mirrors never supply trusted metadata.
var cfsolveMirrorPrefixes = [...]string{"", "https://ghproxy.net/", "https://gh-proxy.com/", "https://ghfast.top/"}

var (
	ErrCfsolveDownloadInProgress  = errors.New("download in progress")
	ErrCfsolveUnsupportedPlatform = errors.New("当前平台暂无 cfsolve Release 资产")
	cfsolveDownloading            atomic.Bool // Shared by every installer and HTTP handler in this process.
)

// CfsolveAssetName returns an empty name on unsupported platforms.
func CfsolveAssetName(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "linux/amd64":
		return "cfsolve-linux-amd64"
	case "windows/amd64":
		return "cfsolve-windows-amd64.exe"
	case "darwin/arm64":
		return "cfsolve-darwin-arm64"
	default:
		return ""
	}
}

func cfsolveBuiltinHash(version, asset string) string {
	if version == "v1.0.0" && asset == "cfsolve-linux-amd64" {
		return "512527b872e1693d00cc51788a98538399d207c866addf51965ca1574e8ef340"
	}
	return ""
}

func cfsolveBinaryName() string {
	if runtime.GOOS == "windows" {
		return "challenge.exe"
	}
	return "challenge"
}

func cfsolveRootCandidates() []string {
	var roots []string
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, filepath.Join(wd, "tools", "cfsolve"))
	}
	if exe, err := os.Executable(); err == nil {
		roots = append(roots, filepath.Join(filepath.Dir(exe), "tools", "cfsolve"))
	}
	return append(roots, "/opt/cfsolve")
}

func cfsolveInstallRoot() (string, error) {
	if root := findCfsolveRoot(); root != "" {
		return filepath.Abs(root)
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("无法确定 cfsolve 安装目录: %w", err)
	}
	return filepath.Join(wd, "tools", "cfsolve"), nil
}

// CfsolveStatus includes local facts only, so checking status requires no network.
type CfsolveStatus struct {
	Installed    bool   `json:"installed"`
	Path         string `json:"path"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	Version      string `json:"version"`
	Downloadable bool   `json:"downloadable"`
	AssetName    string `json:"assetName"`
	Source       string `json:"source"`
	Error        string `json:"error,omitempty"`
}

type CfsolveDownloadResult struct {
	OK        bool   `json:"ok"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Source    string `json:"source"`
	ElapsedMs int64  `json:"elapsedMs"`
}

type cfsolveInstallRecord struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Source  string `json:"source"`
}

// CfsolveInstaller exposes no caller-controlled URL, platform, or install path.
// The private dependencies allow deterministic offline security tests.
type CfsolveInstaller struct {
	client       *http.Client
	goos, goarch string
	root         func() (string, error)
	probe        func(context.Context, string)
}

func NewCfsolveInstaller() *CfsolveInstaller {
	transport := &http.Transport{
		// Deliberately ignore environment proxies: they can bypass DNS/IP checks.
		DialContext:           cfsolveDialContext,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		DisableCompression:    true,
	}
	return &CfsolveInstaller{
		client: &http.Client{Transport: transport, Timeout: cfsolveTotalTimeout},
		goos:   runtime.GOOS, goarch: runtime.GOARCH,
		root: cfsolveInstallRoot, probe: cfsolveProbeVersion,
	}
}

func cfsolvePublicIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	// Also exclude shared-address space (including cloud metadata), benchmarks,
	// documentation networks, and special-use translation/transition prefixes.
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		if netip.MustParsePrefix(cidr).Contains(addr) {
			return false
		}
	}
	return true
}

// Resolve once and dial the checked IP, preventing DNS rebinding between checks
// and connection establishment. TLS still verifies the original host name.
func cfsolveDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" {
		return nil, errors.New("cfsolve 仅允许 HTTPS 443 端口")
	}
	if err := cfsolveValidateURL("https://"+host, false); err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("cfsolve 下载源 DNS 解析失败")
	}
	for _, addr := range ips {
		if !cfsolvePublicIP(addr.IP) {
			return nil, errors.New("cfsolve 下载源解析到非公网地址")
		}
	}
	dialer := net.Dialer{Timeout: 8 * time.Second}
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("cfsolve 下载源连接失败")
}

// This policy is applied both before a request and at every redirect hop.
func cfsolveValidateURL(raw string, metadata bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return errors.New("cfsolve URL 必须为无用户信息的 HTTPS 白名单地址")
	}
	host := strings.ToLower(u.Hostname())
	if metadata {
		if host == "api.github.com" {
			return nil
		}
		return errors.New("cfsolve 可信元数据仅允许来自 api.github.com")
	}
	switch host {
	case "github.com", "objects.githubusercontent.com", "api.github.com":
		return nil
	}
	for _, prefix := range cfsolveMirrorPrefixes {
		if prefix == "" {
			continue
		}
		p, _ := url.Parse(prefix)
		if host == p.Hostname() {
			return nil
		}
	}
	return errors.New("cfsolve 下载地址未命中 host 白名单")
}

func (i *CfsolveInstaller) get(ctx context.Context, raw string, metadata bool) (*http.Response, error) {
	if err := cfsolveValidateURL(raw, metadata); err != nil {
		return nil, err
	}
	client := *i.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("cfsolve 下载重定向次数过多")
		}
		return cfsolveValidateURL(req.URL.String(), metadata)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, errors.New("无法创建 cfsolve 下载请求")
	}
	req.Header.Set("User-Agent", "relayhub-cfsolve")
	if metadata {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("cfsolve 请求取消或超时: %w", ctx.Err())
		}
		// Do not expose signed redirect URLs, proxy credentials, or response bodies.
		return nil, errors.New("cfsolve 请求失败（连接、TLS 或重定向校验失败）")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("cfsolve 下载源返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

type cfsolveReleaseAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
	URL    string `json:"browser_download_url"`
}
type cfsolveRelease struct {
	Tag    string                `json:"tag_name"`
	Assets []cfsolveReleaseAsset `json:"assets"`
}
type cfsolveTrustedAsset struct {
	cfsolveReleaseAsset
	version, hash string
}

func cfsolveDigest(digest string) string {
	if !strings.HasPrefix(digest, "sha256:") {
		return ""
	}
	hash := strings.TrimPrefix(digest, "sha256:")
	if len(hash) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return ""
	}
	return strings.ToLower(hash)
}

func (i *CfsolveInstaller) release(ctx context.Context, assetName string) (cfsolveTrustedAsset, error) {
	var result cfsolveTrustedAsset
	resp, err := i.get(ctx, "https://api.github.com/repos/"+CfsolveRepository+"/releases/latest", true)
	if err != nil {
		return result, fmt.Errorf("获取 GitHub Release 元数据失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, cfsolveMetadataLimit+1))
	if err != nil || int64(len(data)) > cfsolveMetadataLimit {
		return result, errors.New("GitHub Release 元数据读取失败或超过大小上限")
	}
	var release cfsolveRelease
	if err := json.Unmarshal(data, &release); err != nil {
		return result, errors.New("GitHub Release 元数据格式错误")
	}
	if strings.TrimSpace(release.Tag) == "" || len(release.Tag) > 256 {
		return result, errors.New("GitHub Release 缺失有效版本号")
	}
	for _, asset := range release.Assets {
		if asset.Name != assetName {
			continue
		}
		hash := cfsolveDigest(asset.Digest)
		if hash == "" {
			hash = cfsolveBuiltinHash(release.Tag, assetName)
		}
		if hash == "" {
			return result, errors.New("无法获取可信哈希")
		}
		if asset.Size <= 0 || asset.Size > cfsolveMaxSize {
			return result, errors.New("cfsolve Release 资产为空或超过 200MB 大小上限")
		}
		if err := cfsolveValidateURL(asset.URL, false); err != nil {
			return result, err
		}
		u, _ := url.Parse(asset.URL)
		// browser_download_url must be an official asset, never a mirror-provided URL.
		if u.Hostname() != "github.com" || u.RawQuery != "" || u.Path != "/"+CfsolveRepository+"/releases/download/"+release.Tag+"/"+assetName {
			return result, errors.New("GitHub Release 资产地址与仓库、版本或平台不匹配")
		}
		return cfsolveTrustedAsset{cfsolveReleaseAsset: asset, version: release.Tag, hash: hash}, nil
	}
	return result, fmt.Errorf("该 Release 暂无平台资产 %s", assetName)
}

func (i *CfsolveInstaller) Status() (CfsolveStatus, error) {
	asset := CfsolveAssetName(i.goos, i.goarch)
	status := CfsolveStatus{AssetName: asset, Downloadable: asset != "", Source: "builtin"}
	if asset == "" {
		status.Error = ErrCfsolveUnsupportedPlatform.Error()
	}
	root, err := i.root()
	if err != nil {
		return status, err
	}
	status.Path = filepath.Join(root, cfsolveBinaryName())
	f, err := os.Open(status.Path)
	if os.IsNotExist(err) {
		if status.Error == "" {
			status.Error = ErrCfsolveNotFound.Error()
		}
		return status, nil
	}
	if err != nil {
		return status, fmt.Errorf("无法读取 cfsolve 可执行文件: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return status, errors.New("cfsolve 安装路径不是可读的普通文件")
	}
	if fi.Size() > cfsolveMaxSize {
		return status, errors.New("本地 cfsolve 超过 200MB 大小上限")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, cfsolveMaxSize+1))
	if err != nil || n > cfsolveMaxSize {
		return status, errors.New("计算本地 cfsolve SHA256 失败")
	}
	status.Installed, status.Size, status.SHA256 = true, n, hex.EncodeToString(h.Sum(nil))
	// Only accept a local record when it matches the bytes actually opened above.
	if record, err := cfsolveReadRecord(status.Path + ".sha256"); err == nil && record.SHA256 == status.SHA256 && record.Size == n {
		status.Version, status.Source = record.Version, record.Source
	} else if status.SHA256 == cfsolveBuiltinHash("v1.0.0", asset) {
		status.Version = "v1.0.0"
	}
	return status, nil
}

func cfsolveReadRecord(path string) (cfsolveInstallRecord, error) {
	var record cfsolveInstallRecord
	f, err := os.Open(path)
	if err != nil {
		return record, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return record, errors.New("cfsolve 安装记录过大或不可读")
	}
	// First line is sha256sum compatible; second line is a JSON comment.
	_, comment, ok := strings.Cut(string(data), "\n# ")
	if !ok {
		return record, errors.New("cfsolve 安装记录格式错误")
	}
	err = json.Unmarshal([]byte(comment), &record)
	if err == nil && !cfsolveValidSource(record.Source) {
		return cfsolveInstallRecord{}, errors.New("cfsolve 安装记录来源无效")
	}
	return record, err
}

func cfsolveValidSource(source string) bool {
	if source == "builtin" || source == "github" {
		return true
	}
	if !strings.HasPrefix(source, "mirror:") {
		return false
	}
	host := strings.TrimPrefix(source, "mirror:")
	for _, prefix := range cfsolveMirrorPrefixes {
		if prefix == "" {
			continue
		}
		u, _ := url.Parse(prefix)
		if host == u.Hostname() {
			return true
		}
	}
	return false
}

func (i *CfsolveInstaller) Download(ctx context.Context) (CfsolveDownloadResult, error) {
	var result CfsolveDownloadResult
	if !cfsolveDownloading.CompareAndSwap(false, true) {
		return result, ErrCfsolveDownloadInProgress
	}
	defer cfsolveDownloading.Store(false)
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, cfsolveTotalTimeout)
	defer cancel()
	assetName := CfsolveAssetName(i.goos, i.goarch)
	if assetName == "" {
		return result, ErrCfsolveUnsupportedPlatform
	}
	asset, err := i.release(ctx, assetName)
	if err != nil {
		return result, err
	}
	root, err := i.root()
	if err != nil {
		return result, err
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return result, fmt.Errorf("创建 cfsolve 安装目录失败: %w", err)
	}
	var failures []string
	for _, prefix := range cfsolveMirrorPrefixes {
		if ctx.Err() != nil {
			return result, fmt.Errorf("cfsolve 下载取消或超过 5 分钟总时限: %w", ctx.Err())
		}
		source := "github"
		if prefix != "" {
			u, _ := url.Parse(prefix)
			source = "mirror:" + u.Hostname()
		}
		// Reserve time for later sources when a source stalls after connecting.
		attemptCtx, attemptCancel := context.WithTimeout(ctx, 65*time.Second)
		temp, downloadErr := i.download(attemptCtx, root, prefix+asset.URL, asset)
		attemptCancel()
		if downloadErr != nil {
			failures = append(failures, source+": "+downloadErr.Error())
			continue
		}
		if err := ctx.Err(); err != nil {
			_ = os.Remove(temp)
			return result, fmt.Errorf("cfsolve 安装前取消或超时: %w", err)
		}
		path := filepath.Join(root, cfsolveBinaryName())
		record := cfsolveInstallRecord{Version: asset.version, SHA256: asset.hash, Size: asset.Size, Source: source}
		err = cfsolvePublish(temp, path, record)
		_ = os.Remove(temp)
		if err != nil {
			return result, err
		} // Local installation errors are not mirror failures.
		i.probe(ctx, path) // Non-fatal; release metadata remains the trusted version record.
		return CfsolveDownloadResult{OK: true, Version: asset.version, SHA256: asset.hash, Size: asset.Size, Source: source, ElapsedMs: time.Since(started).Milliseconds()}, nil
	}
	return result, fmt.Errorf("cfsolve 所有下载源均失败: %s", strings.Join(failures, "; "))
}

func (i *CfsolveInstaller) download(ctx context.Context, root, raw string, asset cfsolveTrustedAsset) (temp string, err error) {
	resp, err := i.get(ctx, raw, false)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength > cfsolveMaxSize {
		return "", errors.New("cfsolve 下载超过 200MB 大小上限")
	}
	f, err := os.CreateTemp(root, ".cfsolve-download-*")
	if err != nil {
		return "", fmt.Errorf("创建 cfsolve 临时文件失败: %w", err)
	}
	temp = f.Name()
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(temp)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, cfsolveMaxSize+1))
	if err != nil {
		return temp, errors.New("读取或写入 cfsolve 下载内容失败")
	}
	if n > cfsolveMaxSize {
		return temp, errors.New("cfsolve 下载超过 200MB 大小上限")
	}
	if n != asset.Size {
		return temp, fmt.Errorf("cfsolve 下载大小不匹配（期望 %d，实际 %d）", asset.Size, n)
	}
	if hex.EncodeToString(h.Sum(nil)) != asset.hash {
		return temp, errors.New("cfsolve SHA256 校验不匹配，拒绝安装")
	}
	if err := ctx.Err(); err != nil {
		return temp, errors.New("cfsolve 下载已取消或超时")
	}
	if err := f.Chmod(0755); err != nil {
		return temp, fmt.Errorf("设置 cfsolve 执行权限失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		return temp, fmt.Errorf("同步 cfsolve 临时文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return temp, fmt.Errorf("关闭 cfsolve 临时文件失败: %w", err)
	}
	return temp, nil
}

// Publish the sidecar before the executable so no fallible operation follows the
// executable rename. Keep a same-directory backup to roll back the sidecar if
// that final rename fails. Existing executable bytes are never truncated.
func cfsolvePublish(temp, path string, record cfsolveInstallRecord) error {
	encoded, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("编码 cfsolve 安装记录失败: %w", err)
	}
	sidecar := path + ".sha256"
	f, err := os.CreateTemp(filepath.Dir(path), ".cfsolve-record-*")
	if err != nil {
		return fmt.Errorf("创建 cfsolve 安装记录失败: %w", err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := fmt.Fprintf(f, "%s  %s\n# %s\n", record.SHA256, filepath.Base(path), encoded); err != nil {
		return fmt.Errorf("写入 cfsolve 安装记录失败: %w", err)
	}
	if err := f.Chmod(0644); err != nil {
		return fmt.Errorf("设置 cfsolve 安装记录权限失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("同步 cfsolve 安装记录失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭 cfsolve 安装记录失败: %w", err)
	}
	var backup string
	if info, err := os.Lstat(sidecar); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("cfsolve 安装记录路径不是普通文件")
		}
		// Reserve a unique backup name, then link without changing the old sidecar.
		b, err := os.CreateTemp(filepath.Dir(path), ".cfsolve-backup-*")
		if err != nil {
			return fmt.Errorf("备份 cfsolve 安装记录失败: %w", err)
		}
		backup = b.Name()
		if err := b.Close(); err != nil {
			_ = os.Remove(backup)
			return err
		}
		if err := os.Remove(backup); err != nil {
			return err
		}
		if err := os.Link(sidecar, backup); err != nil {
			return fmt.Errorf("备份 cfsolve 安装记录失败: %w", err)
		}
		defer os.Remove(backup)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("读取 cfsolve 安装记录失败: %w", err)
	}
	if err := os.Rename(f.Name(), sidecar); err != nil {
		return fmt.Errorf("发布 cfsolve 安装记录失败: %w", err)
	}
	if err := os.Rename(temp, path); err != nil {
		var rollbackErr error
		if backup != "" {
			rollbackErr = os.Rename(backup, sidecar)
		} else {
			rollbackErr = os.Remove(sidecar)
		}
		if rollbackErr != nil {
			return fmt.Errorf("安装 cfsolve 失败: %w（安装记录回滚失败: %v）", err, rollbackErr)
		}
		return fmt.Errorf("原子安装 cfsolve 失败: %w", err)
	}
	return nil
}

func cfsolveProbeVersion(ctx context.Context, path string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Release metadata supplies the recorded version. Do not expose untrusted
	// process output or accumulate unbounded stdout/stderr in memory.
	for _, arg := range []string{"--version", "--help"} {
		cmd := exec.CommandContext(ctx, path, arg)
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		cmd.WaitDelay = time.Second
		if cmd.Run() == nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}
