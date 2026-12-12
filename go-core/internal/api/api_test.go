package api

import "context"

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	_ "relayhub/internal/store/sqlite"
	"strconv"
	"testing"
	"time"

	"relayhub/internal/secure"
	"relayhub/internal/service"
	"relayhub/internal/store"
)

func newMockUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	nowTS := time.Now().Unix()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>API Test Relay</title></head></html>`))
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"system_name": "API Test Relay", "quota_per_unit": 500000,
				"checkin_enabled": true, "password_login_enabled": true,
			},
		})
	})
	mux.HandleFunc("/api/user/login", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["password"] != "pass123" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "密码错误"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"access_token": "tok-1", "token_type": "Bearer",
				"user": map[string]any{"username": "u1", "group": "default", "quota": 2500000, "used_quota": 500000, "request_count": 1},
			},
		})
	})
	mux.HandleFunc("/api/user/self", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"username": "u1", "group": "default", "quota": 2500000, "used_quota": 500000, "request_count": 1},
		})
	})
	mux.HandleFunc("/api/user/checkin", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"enabled": true, "stats": map[string]any{"checked_in_today": true}},
		})
	})
	mux.HandleFunc("/api/log/self/stat", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota": 500000}})
	})
	mux.HandleFunc("/api/log/self", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"total": 1,
				"items": []map[string]any{{
					"id": 1, "created_at": nowTS - 30, "model_name": "gpt-4o",
					"quota": 500000, "prompt_tokens": 100, "completion_tokens": 50,
					"token_name": "default", "request_id": "req-api-1",
				}},
			},
		})
	})
	mux.HandleFunc("/api/pricing", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    []map[string]any{{"model_name": "gpt-4o", "quota_type": 0, "model_ratio": 1.0, "completion_ratio": 2}},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), store.Options{Path: filepath.Join(dir, "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close(context.Background()) })
	kr, err := secure.LoadKeyring(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := service.NewManager(context.Background(), st, kr, dir)
	if err != nil {
		t.Fatal(err)
	}
	return New(mgr, dir)
}

func TestModelSquareIntervalSettingsRoundTrip(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	initial := doJSONReq(t, h, http.MethodGet, "/api/settings", nil)
	if got := initial["data"].(map[string]any)["model_square_interval_minutes"]; got != float64(5) {
		t.Fatalf("default interval=%v", got)
	}
	for _, tc := range []struct{ input, want int }{{0, 5}, {-1, 5}, {1, 1}, {7, 7}, {1440, 1440}, {1441, 1440}} {
		response := doJSONReq(t, h, http.MethodPut, "/api/settings", map[string]any{
			"model_square_interval_minutes": tc.input,
			"sync_interval_minutes":         17,
		})
		if ok, _ := response["ok"].(bool); !ok {
			t.Fatalf("save settings: %+v", response)
		}
		read := doJSONReq(t, h, http.MethodGet, "/api/settings", nil)["data"].(map[string]any)
		if read["model_square_interval_minutes"] != float64(tc.want) || read["sync_interval_minutes"] != float64(17) {
			t.Fatalf("input=%d settings=%+v", tc.input, read)
		}
		persisted, err := srv.mgr.Store().GetSettings(context.Background())
		if err != nil || persisted.ModelSquareIntervalMinutes != tc.want {
			t.Fatalf("settings not persisted: %+v %v", persisted, err)
		}
	}
}

func doJSONReq(t *testing.T, h http.Handler, method, path string, body any) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s invalid JSON (%d): %v body=%s", method, path, rec.Code, err, rec.Body.String())
	}
	return out
}

func TestAPIAddAndSaveImmediatelyPopulateDashboardLogsAndModels(t *testing.T) {
	upstream := newMockUpstream(t)
	srv := newTestServer(t)
	h := srv.Handler()

	// Add with wrong password -> error state, then fix via PUT /api/sites/{id}.
	addResp := doJSONReq(t, h, http.MethodPost, "/api/sites", map[string]any{
		"base_url": upstream.URL,
		"account":  "u1",
		"password": "bad",
	})
	if ok, _ := addResp["ok"].(bool); !ok {
		t.Fatalf("POST /api/sites failed: %+v", addResp)
	}
	addData := addResp["data"].(map[string]any)
	site := addData["site"].(map[string]any)
	siteID := int64(site["id"].(float64))

	putResp := doJSONReq(t, h, http.MethodPut, "/api/sites/"+strconv.FormatInt(siteID, 10), map[string]any{
		"base_url": upstream.URL,
		"account":  "u1",
		"password": "pass123",
	})
	if ok, _ := putResp["ok"].(bool); !ok {
		t.Fatalf("PUT /api/sites failed: %+v", putResp)
	}
	updated := putResp["data"].(map[string]any)
	if updated["status"] != "active" || updated["last_sync_at"] == "" {
		t.Fatalf("expected active & synced right after PUT save: %+v", updated)
	}

	dash := doJSONReq(t, h, http.MethodGet, "/api/dashboard?days=14&top=10", nil)
	dashData := dash["data"].(map[string]any)
	if dashData["total_balance"].(float64) <= 0 || dashData["today_cost"].(float64) <= 0 {
		t.Fatalf("expected dashboard balance & cost immediately: %+v", dashData)
	}

	logs := doJSONReq(t, h, http.MethodGet, "/api/logs", nil)
	logsData := logs["data"].(map[string]any)
	if logsData["total"].(float64) != 1 {
		t.Fatalf("expected 1 usage log immediately: %+v", logsData)
	}

	plaza := doJSONReq(t, h, http.MethodGet, "/api/plaza/pricing", nil)
	plazaItems := plaza["data"].([]any)
	if len(plazaItems) != 1 {
		t.Fatalf("expected 1 model in plaza immediately: %+v", plaza)
	}

	perfSummary := doJSONReq(t, h, http.MethodGet, "/api/perf-metrics/summary?hours=24&recent_model=gpt-4o", nil)
	if ok, _ := perfSummary["success"].(bool); !ok {
		t.Fatalf("expected /api/perf-metrics/summary success=true, got %+v", perfSummary)
	}
}

func TestNotificationSettingsSecretsRedacted(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	doJSONReq(t, h, http.MethodPut, "/api/settings", map[string]any{
		"notify_enabled": true, "smtp_enabled": true, "smtp_password": "mail-secret", "qq_bot_enabled": true, "qq_bot_secret": "bot-secret",
	})
	got := doJSONReq(t, h, http.MethodGet, "/api/settings", nil)
	data := got["data"].(map[string]any)
	if data["smtp_password"] != "***" || data["qq_bot_secret"] != "***" {
		t.Fatalf("secrets leaked: smtp=%v qq=%v", data["smtp_password"], data["qq_bot_secret"])
	}
}
