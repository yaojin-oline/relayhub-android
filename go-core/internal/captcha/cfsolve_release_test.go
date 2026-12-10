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
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type cfsolveTestTransport func(*http.Request) (*http.Response, error)

func (f cfsolveTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func cfsolveTestResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}
func cfsolveTestHash(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}
func cfsolveTestInstaller(t *testing.T, fn cfsolveTestTransport) *CfsolveInstaller {
	t.Helper()
	root := t.TempDir()
	i := NewCfsolveInstaller()
	i.client = &http.Client{Transport: fn}
	i.root = func() (string, error) { return root, nil }
	i.goos, i.goarch = "linux", "amd64"
	i.probe = func(context.Context, string) {}
	return i
}
func cfsolveTestRelease(t *testing.T, tag, digest string, size int64) string {
	t.Helper()
	asset := CfsolveAssetName("linux", "amd64")
	data, err := json.Marshal(cfsolveRelease{Tag: tag, Assets: []cfsolveReleaseAsset{{Name: asset, Size: size, Digest: digest, URL: "https://github.com/" + CfsolveRepository + "/releases/download/" + tag + "/" + asset}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
func cfsolveTestExisting(t *testing.T, i *CfsolveInstaller) string {
	t.Helper()
	root, err := i.root()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, cfsolveBinaryName())
	if err := os.WriteFile(path, []byte("previous executable"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".sha256", []byte("previous audit record"), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}
func cfsolveTestPreserved(t *testing.T, path string) {
	t.Helper()
	for file, want := range map[string]string{path: "previous executable", path + ".sha256": "previous audit record"} {
		data, err := os.ReadFile(file)
		if err != nil || string(data) != want {
			t.Fatalf("existing file changed: %s: %q %v", file, data, err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".cfsolve-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary files leaked: %v %v", matches, err)
	}
}

func TestCfsolvePlatform(t *testing.T) {
	for _, tc := range []struct{ os, arch, want string }{
		{"linux", "amd64", "cfsolve-linux-amd64"}, {"windows", "amd64", "cfsolve-windows-amd64.exe"}, {"darwin", "arm64", "cfsolve-darwin-arm64"}, {"linux", "arm64", ""}, {"darwin", "amd64", ""},
	} {
		if got := CfsolveAssetName(tc.os, tc.arch); got != tc.want {
			t.Errorf("%s/%s = %q", tc.os, tc.arch, got)
		}
	}
	i := cfsolveTestInstaller(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("unsupported platform reached network")
		return nil, nil
	})
	i.goarch = "riscv64"
	if _, err := i.Download(context.Background()); !errors.Is(err, ErrCfsolveUnsupportedPlatform) {
		t.Fatalf("unsupported error = %v", err)
	}
	status, err := i.Status()
	if err != nil || status.Downloadable || status.Error == "" || status.Installed {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestCfsolveDigestFallback(t *testing.T) {
	for _, digest := range []string{"", "sha256:bad", "sha512:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("x", 64)} {
		t.Run(digest, func(t *testing.T) {
			i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.github.com" || r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("User-Agent") != "relayhub-cfsolve" {
					t.Fatalf("bad metadata request: %v", r)
				}
				return cfsolveTestResponse(200, cfsolveTestRelease(t, "v1.0.0", digest, 100)), nil
			})
			asset, err := i.release(context.Background(), "cfsolve-linux-amd64")
			if err != nil || asset.hash != "512527b872e1693d00cc51788a98538399d207c866addf51965ca1574e8ef340" {
				t.Fatalf("fallback=%+v err=%v", asset, err)
			}
		})
	}
	t.Run("unknown version refuses untrusted hash", func(t *testing.T) {
		calls := 0
		i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
			calls++
			return cfsolveTestResponse(200, cfsolveTestRelease(t, "v9.0.0", "", 10)), nil
		})
		_, err := i.Download(context.Background())
		if err == nil || !strings.Contains(err.Error(), "无法获取可信哈希") || calls != 1 {
			t.Fatalf("err=%v calls=%d", err, calls)
		}
	})
	t.Run("API digest takes precedence", func(t *testing.T) {
		hash := strings.Repeat("a", 64)
		i := cfsolveTestInstaller(t, func(*http.Request) (*http.Response, error) {
			return cfsolveTestResponse(200, cfsolveTestRelease(t, "v1.0.0", "sha256:"+hash, 10)), nil
		})
		asset, err := i.release(context.Background(), "cfsolve-linux-amd64")
		if err != nil || asset.hash != hash {
			t.Fatalf("asset=%+v err=%v", asset, err)
		}
	})
}

func TestCfsolveMirrorFailoverAndAtomicInstall(t *testing.T) {
	payload := "verified executable"
	var hosts []string
	i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.github.com" {
			return cfsolveTestResponse(200, cfsolveTestRelease(t, "v2.0.0", "sha256:"+cfsolveTestHash(payload), int64(len(payload)))), nil
		}
		hosts = append(hosts, r.URL.Host)
		switch r.URL.Host {
		case "github.com":
			return cfsolveTestResponse(503, "failed"), nil
		case "ghproxy.net":
			return cfsolveTestResponse(200, strings.Repeat("x", len(payload))), nil // checksum failure must also fail over
		case "gh-proxy.com":
			if !strings.HasPrefix(r.URL.Path, "/https://github.com/"+CfsolveRepository+"/") {
				t.Fatalf("mirror URL = %s", r.URL)
			}
			return cfsolveTestResponse(200, payload), nil
		default:
			t.Fatalf("unexpected host %s", r.URL.Host)
			return nil, nil
		}
	})
	path := cfsolveTestExisting(t, i)
	profiles := filepath.Join(filepath.Dir(path), "profiles")
	if err := os.Mkdir(profiles, 0755); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(profiles, "keep.json")
	if err := os.WriteFile(profile, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	probes := 0
	i.probe = func(_ context.Context, got string) {
		probes++
		if got != path {
			t.Errorf("probe path=%s", got)
		}
	}
	result, err := i.Download(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Version != "v2.0.0" || result.Source != "mirror:gh-proxy.com" || result.SHA256 != cfsolveTestHash(payload) || result.Size != int64(len(payload)) || probes != 1 {
		t.Fatalf("result=%+v probes=%d", result, probes)
	}
	if !reflect.DeepEqual(hosts, []string{"github.com", "ghproxy.net", "gh-proxy.com"}) {
		t.Fatalf("hosts=%v", hosts)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != payload {
		t.Fatalf("installed=%q err=%v", data, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("file permissions=%v err=%v", info, err)
	}
	record, err := os.ReadFile(path + ".sha256")
	if err != nil || !strings.HasPrefix(string(record), result.SHA256+"  "+cfsolveBinaryName()+"\n# ") {
		t.Fatalf("record=%s err=%v", record, err)
	}
	status, err := i.Status()
	if err != nil || !status.Installed || status.Version != result.Version || status.Source != result.Source || status.SHA256 != result.SHA256 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	if data, err := os.ReadFile(profile); err != nil || string(data) != "keep" {
		t.Fatalf("profile changed: %q %v", data, err)
	}
	// A stale sidecar cannot misattribute a changed executable's version/source.
	if err := os.WriteFile(path, []byte("replacement"), 0755); err != nil {
		t.Fatal(err)
	}
	status, err = i.Status()
	if err != nil || status.Version != "" || status.Source != "builtin" {
		t.Fatalf("stale record trusted: %+v %v", status, err)
	}
}

func TestCfsolveHashMismatchPreservesExisting(t *testing.T) {
	payload := "untrusted executable"
	calls := 0
	i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.github.com" {
			return cfsolveTestResponse(200, cfsolveTestRelease(t, "v2.0.0", "sha256:"+strings.Repeat("a", 64), int64(len(payload)))), nil
		}
		calls++
		resp := cfsolveTestResponse(200, payload)
		resp.Header.Set("Digest", "sha256:"+cfsolveTestHash(payload)) // Must never trust download headers.
		return resp, nil
	})
	path := cfsolveTestExisting(t, i)
	_, err := i.Download(context.Background())
	if err == nil || !strings.Contains(err.Error(), "SHA256 校验不匹配") || calls != 4 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
	cfsolveTestPreserved(t, path)
}

// An inexpensive reader that generates max+1 bytes without allocating 200MB.
type cfsolveZeroReader struct{}

func (cfsolveZeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestCfsolveOversize(t *testing.T) {
	for _, mode := range []string{"metadata", "content-length", "stream"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "api.github.com" {
					size := int64(1)
					if mode == "metadata" {
						size = cfsolveMaxSize + 1
					}
					return cfsolveTestResponse(200, cfsolveTestRelease(t, "v2.0.0", "sha256:"+strings.Repeat("a", 64), size)), nil
				}
				calls++
				if mode == "content-length" {
					resp := cfsolveTestResponse(200, "")
					resp.ContentLength = cfsolveMaxSize + 1
					return resp, nil
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), ContentLength: -1, Body: io.NopCloser(io.LimitReader(cfsolveZeroReader{}, cfsolveMaxSize+1))}, nil
			})
			path := cfsolveTestExisting(t, i)
			_, err := i.Download(context.Background())
			if err == nil || !strings.Contains(err.Error(), "200MB") {
				t.Fatalf("error=%v", err)
			}
			if mode == "metadata" && calls != 0 {
				t.Fatalf("oversize metadata reached downloads: %d", calls)
			}
			cfsolveTestPreserved(t, path)
		})
	}
}

func TestCfsolveConcurrentDownload(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		close(entered)
		<-release
		return cfsolveTestResponse(500, ""), nil
	})
	done := make(chan error, 1)
	go func() { _, err := i.Download(context.Background()); done <- err }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first download did not start")
	}
	_, second := NewCfsolveInstaller().Download(context.Background())
	close(release)
	first := <-done
	if !errors.Is(second, ErrCfsolveDownloadInProgress) || first == nil || calls.Load() != 1 {
		t.Fatalf("first=%v second=%v calls=%d", first, second, calls.Load())
	}
	if cfsolveDownloading.Load() {
		t.Fatal("download lock leaked after failure")
	}
}

func TestCfsolveURLAndRedirectPolicy(t *testing.T) {
	for _, raw := range []string{
		"http://github.com/a", "https://localhost/a", "https://127.0.0.1/a", "https://[::1]/a", "https://github.com.evil.test/a", "https://github.com@evil.test/a", "https://user:secret@github.com/a", "https://github.com:8443/a", "https://github.com./a", "https://evil.test/https://github.com/a", "https://github.com/a#fragment",
	} {
		if err := cfsolveValidateURL(raw, false); err == nil {
			t.Errorf("accepted unsafe URL %s", raw)
		}
	}
	for _, raw := range []string{"https://github.com/a", "https://objects.githubusercontent.com/a", "https://api.github.com/a", "https://ghproxy.net/https://github.com/a", "https://gh-proxy.com/https://github.com/a", "https://ghfast.top/https://github.com/a"} {
		if err := cfsolveValidateURL(raw, false); err != nil {
			t.Errorf("rejected allowed URL %s: %v", raw, err)
		}
	}
	for _, tc := range []struct {
		metadata bool
		location string
		allowed  bool
	}{
		{true, "https://ghproxy.net/metadata", false}, {true, "https://github.com/metadata", false},
		{false, "https://evil.test/a", false}, {false, "http://github.com/a", false},
		{false, "https://127.0.0.1/a", false}, {false, "https://objects.githubusercontent.com/a", true},
	} {
		t.Run(fmt.Sprintf("%t/%s", tc.metadata, tc.location), func(t *testing.T) {
			calls := 0
			i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					resp := cfsolveTestResponse(302, "")
					resp.Header.Set("Location", tc.location)
					return resp, nil
				}
				return cfsolveTestResponse(200, "done"), nil
			})
			initial := "https://github.com/a"
			if tc.metadata {
				initial = "https://api.github.com/a"
			}
			resp, err := i.get(context.Background(), initial, tc.metadata)
			if resp != nil {
				resp.Body.Close()
			}
			if tc.allowed {
				if err != nil || calls != 2 {
					t.Fatalf("err=%v calls=%d", err, calls)
				}
			} else if err == nil || calls != 1 {
				t.Fatalf("unsafe redirect followed: err=%v calls=%d", err, calls)
			}
		})
	}
	for _, raw := range []string{"127.0.0.1", "::1", "10.1.2.3", "192.168.1.2", "169.254.169.254", "fc00::1", "fe80::1", "0.0.0.0", "224.0.0.1", "::ffff:127.0.0.1", "100.100.100.200", "198.18.0.1", "192.0.2.1", "2001:db8::1"} {
		if cfsolvePublicIP(net.ParseIP(raw)) {
			t.Errorf("accepted internal IP %s", raw)
		}
	}
}

func TestCfsolveAtomicPublishFailure(t *testing.T) {
	for _, scenario := range []string{"sidecar directory", "rename fails without sidecar", "rename fails with sidecar"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			temp := filepath.Join(root, "download")
			if err := os.WriteFile(temp, []byte("new"), 0755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, cfsolveBinaryName())
			if scenario == "sidecar directory" {
				if err := os.WriteFile(path, []byte("old"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path+".sha256", 0755); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(path, 0755); err != nil {
					t.Fatal(err)
				}
				if scenario == "rename fails with sidecar" {
					if err := os.WriteFile(path+".sha256", []byte("old record"), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			err := cfsolvePublish(temp, path, cfsolveInstallRecord{Version: "v2", SHA256: strings.Repeat("a", 64), Size: 3, Source: "github"})
			if err == nil {
				t.Fatal("publication should fail")
			}
			switch scenario {
			case "sidecar directory":
				data, err := os.ReadFile(path)
				if err != nil || string(data) != "old" {
					t.Fatalf("old executable changed: %q %v", data, err)
				}
			case "rename fails with sidecar":
				data, err := os.ReadFile(path + ".sha256")
				if err != nil || string(data) != "old record" {
					t.Fatalf("old record changed: %q %v", data, err)
				}
			default:
				if _, err := os.Stat(path + ".sha256"); !os.IsNotExist(err) {
					t.Fatalf("sidecar not rolled back: %v", err)
				}
			}
		})
	}
}

func TestCfsolveInstallBecomesAvailable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CF_SOLVE_ROOT", root)
	if CfsolveAvailable() {
		t.Fatal("empty root reported installed")
	}
	if _, err := os.Stat(filepath.Join(root, cfsolveBinaryName())); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, cfsolveBinaryName()), []byte("new"), 0755); err != nil {
		t.Fatal(err)
	}
	if !CfsolveAvailable() || findCfsolveRoot() != root {
		t.Fatal("installation not visible without restart")
	}
}

func TestCfsolveCanceledDownloadPreservesExisting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	i := cfsolveTestInstaller(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.github.com" {
			cancel()
			return nil, ctx.Err()
		}
		t.Fatal("canceled metadata request reached downloads")
		return nil, nil
	})
	path := cfsolveTestExisting(t, i)
	if _, err := i.Download(ctx); err == nil {
		t.Fatal("canceled download succeeded")
	}
	if cfsolveDownloading.Load() {
		t.Fatal("cancellation leaked singleton lock")
	}
	cfsolveTestPreserved(t, path)
}
