package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"relayhub/internal/model"
	"relayhub/internal/netx"
)

func TestNewAPILoginSolvesTurnstile(t *testing.T) {
	// Exercise the paid fallback deterministically; the real local-browser path
	// has its own opt-in integration test.
	t.Setenv("RELAYHUB_BROWSER", `Z:\missing\chrome.exe`)
	var polls int32
	captchaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/in.php":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 1, "request": "task-1"})
		case "/res.php":
			if atomic.AddInt32(&polls, 1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": 0, "request": "CAPCHA_NOT_READY"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 1, "request": "turnstile-token"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer captchaSrv.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"system_name": "Test", "quota_per_unit": 500000,
				"password_login_enabled": true, "turnstile_check": true,
				"turnstile_site_key": "site-key", "checkin_enabled": false,
			},
		})
	})
	mux.HandleFunc("/api/user/login", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("turnstile") != "turnstile-token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "Turnstile token is empty"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"access_token": "token", "token_type": "Bearer",
				"user": map[string]any{"username": "tester", "quota": 500000},
			},
		})
	})
	mux.HandleFunc("/api/user/self", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"username": "tester", "quota": 500000},
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><title>Test Relay</title></head></html>"))
	})
	siteSrv := httptest.NewServer(mux)
	defer siteSrv.Close()

	settings := model.DefaultSettings()
	settings.CaptchaProvider = "2captcha"
	settings.CaptchaBaseURL = captchaSrv.URL
	settings.CaptchaAPIKey = "api-key"
	settings.CaptchaTimeout = 5
	client, err := netx.New(siteSrv.URL, settings)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	site := &model.Site{BaseURL: siteSrv.URL, Domain: "127.0.0.1", Account: "tester"}
	adapter := NewNewAPI(client, site, settings, Rule{})
	result, err := adapter.Login(context.Background(), "tester", "password123")
	if err != nil {
		t.Fatal(err)
	}
	if result.Overview == nil || result.Overview.AccountName != "tester" {
		t.Fatalf("unexpected login result: %+v", result)
	}
}
