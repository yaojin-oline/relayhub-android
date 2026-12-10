package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"relayhub/internal/captcha"
)

type cfsolveStubInstaller struct {
	status captcha.CfsolveStatus
	result captcha.CfsolveDownloadResult
	err    error
	calls  int
}

func (i *cfsolveStubInstaller) Status() (captcha.CfsolveStatus, error) { return i.status, i.err }
func (i *cfsolveStubInstaller) Download(context.Context) (captcha.CfsolveDownloadResult, error) {
	i.calls++
	return i.result, i.err
}
func cfsolveUseStub(t *testing.T, stub *cfsolveStubInstaller) {
	t.Helper()
	previous := cfsolveInstaller
	cfsolveInstaller = stub
	t.Cleanup(func() { cfsolveInstaller = previous })
}

func TestCfsolveStatusRouteContract(t *testing.T) {
	// Use the real route registration and middleware; status requires no manager.
	h := New(nil, t.TempDir()).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tools/cfsolve", nil))
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"installed", "path", "size", "sha256", "version", "downloadable", "assetName", "source"} {
		if _, ok := body[key]; !ok {
			t.Errorf("missing field %s: %s", key, rec.Body.String())
		}
	}
	if _, wrapped := body["data"]; wrapped {
		t.Fatal("status response must be flat")
	}
}

func TestCfsolveDownloadConflictHTTP(t *testing.T) {
	// The package-level downloader lock is exercised with simultaneous real
	// downloads in captcha.TestCfsolveConcurrentDownload. Check its HTTP mapping.
	stub := &cfsolveStubInstaller{err: captcha.ErrCfsolveDownloadInProgress}
	cfsolveUseStub(t, stub)
	h := New(nil, t.TempDir()).Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/tools/cfsolve/download", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 409 || body.OK || body.Error != "download in progress" || stub.calls != 1 {
		t.Fatalf("status=%d body=%s calls=%d", rec.Code, rec.Body.String(), stub.calls)
	}
}

func TestCfsolveDownloadHTTPResults(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
	}{
		{"success", nil, 200}, {"unsupported", captcha.ErrCfsolveUnsupportedPlatform, 400}, {"untrusted hash", errors.New("无法获取可信哈希"), 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &cfsolveStubInstaller{err: tc.err, result: captcha.CfsolveDownloadResult{OK: true, Version: "v2.0.0", SHA256: strings.Repeat("a", 64), Size: 42, Source: "github", ElapsedMs: 123}}
			cfsolveUseStub(t, stub)
			rec := httptest.NewRecorder()
			DownloadHandler(rec, httptest.NewRequest(http.MethodPost, "/api/tools/cfsolve/download", nil))
			if rec.Code != tc.code {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.err == nil {
				for _, key := range []string{"ok", "version", "sha256", "size", "source", "elapsedMs"} {
					if _, ok := body[key]; !ok {
						t.Errorf("missing %s: %v", key, body)
					}
				}
				if body["ok"] != true || body["version"] != "v2.0.0" || body["source"] != "github" || body["size"] != float64(42) || body["elapsedMs"] != float64(123) {
					t.Fatalf("body=%v", body)
				}
			} else if body["ok"] != false || body["error"] != tc.err.Error() {
				t.Fatalf("body=%v", body)
			}
		})
	}
}

func TestCfsolveRejectsCallerURL(t *testing.T) {
	stub := &cfsolveStubInstaller{}
	cfsolveUseStub(t, stub)
	for _, tc := range []struct{ query, body string }{
		{"?url=https://evil.test", ""}, {"", `{"url":"https://evil.test"}`}, {"", `{"path":"/tmp/overwrite"}`}, {"", `{"mirror":"https://evil.test"}`}, {"", "null"}, {"", "[]"}, {"", "{}{}"}, {"", strings.Repeat("x", 1025)},
	} {
		rec := httptest.NewRecorder()
		DownloadHandler(rec, httptest.NewRequest(http.MethodPost, "/api/tools/cfsolve/download"+tc.query, strings.NewReader(tc.body)))
		if rec.Code != 400 {
			t.Errorf("query=%q body=%q status=%d", tc.query, tc.body, rec.Code)
		}
	}
	if stub.calls != 0 {
		t.Fatalf("invalid parameters reached installer: %d", stub.calls)
	}
}
