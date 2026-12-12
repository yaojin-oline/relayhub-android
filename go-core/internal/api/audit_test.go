package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"relayhub/internal/adapters"
	"relayhub/internal/model"
)

func execAuditSQL(t *testing.T, s *Server, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(s.dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func auditRequest(t *testing.T, s *Server, method, path string, body any, wantStatus int) envelope {
	t.Helper()
	var data bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&data).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &data)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var out envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if rec.Code != wantStatus {
		t.Fatalf("%s: status=%d want=%d body=%s", path, rec.Code, wantStatus, rec.Body.String())
	}
	if wantStatus >= 400 && (out.OK || out.Error == "" || out.Data != nil) {
		t.Fatalf("failure disguised as success: %+v", out)
	}
	return out
}

func TestMetaAndExportReportReadFailures(t *testing.T) {
	for _, tc := range []struct {
		name, path, sql string
		missingRules    bool
	}{
		{name: "meta", path: "/api/meta", sql: "DROP TABLE snapshots"},
		{name: "sites", path: "/api/export", sql: "DROP TABLE sites"},
		{name: "daily", path: "/api/export", sql: "DROP TABLE daily_stats"},
		{name: "models", path: "/api/export", sql: "DROP TABLE models"},
		{name: "rules", path: "/api/export", missingRules: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			if !tc.missingRules {
				if err := s.mgr.SaveRules([]byte(adapters.DefaultRulesJSON())); err != nil {
					t.Fatal(err)
				}
			}
			if tc.sql != "" {
				execAuditSQL(t, s, tc.sql)
			}
			auditRequest(t, s, http.MethodGet, tc.path, nil, http.StatusInternalServerError)
		})
	}
	s := newTestServer(t)
	if err := s.mgr.SaveRules([]byte(adapters.DefaultRulesJSON())); err != nil {
		t.Fatal(err)
	}
	if !auditRequest(t, s, http.MethodGet, "/api/export", nil, http.StatusOK).OK {
		t.Fatal("valid export failed")
	}
}

func TestProxyRefreshReportsFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	s := newTestServer(t)
	settings := s.mgr.Settings()
	settings.ProxySubscription = upstream.URL
	if err := s.mgr.SaveSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	auditRequest(t, s, http.MethodPost, "/api/proxy/refresh", nil, http.StatusBadGateway)
}

func TestSaveRulesPreservesValidRulesOnInvalidInput(t *testing.T) {
	s := newTestServer(t)
	const valid = `{"example.com":{"enabled":true,"login_path":"/custom"}}`
	auditRequest(t, s, http.MethodPut, "/api/rules", map[string]string{"json": valid}, http.StatusOK)
	for _, invalid := range []string{`{"example.com":{"enabled":true,"headers":{"X":5}}}`, `null`, `{"example.com":{"quota_per_unit":"bad"}}`} {
		auditRequest(t, s, http.MethodPut, "/api/rules", map[string]string{"json": invalid}, http.StatusBadRequest)
		saved, err := os.ReadFile(filepath.Join(s.dataDir, "domain_rules.json"))
		if err != nil || string(saved) != valid || s.mgr.Rules().Match("example.com").LoginPath != "/custom" {
			t.Fatalf("valid rules overwritten: %s %v", saved, err)
		}
	}
}

func TestProfileThresholdDefaultsAgreeAcrossAPIStoreAndAnalysis(t *testing.T) {
	s := newTestServer(t)
	for _, value := range []float64{0, -1, 2.5} {
		response := auditRequest(t, s, http.MethodPut, "/api/settings", map[string]float64{"profile_threshold": value}, http.StatusOK)
		want := value
		if want <= 0 {
			want = model.DefaultProfileThreshold
		}
		settings, err := s.mgr.Store().GetSettings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		analysis, err := s.mgr.Analysis(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if response.Data.(map[string]any)["profile_threshold"] != want || settings.ProfileThreshold != want || analysis.Profile.Threshold != want {
			t.Fatalf("inconsistent threshold for %v: %+v %+v", value, settings, analysis.Profile)
		}
	}
}

func TestLoginReportsViewReadFailureAfterSuccessfulPrime(t *testing.T) {
	upstream := newMockUpstream(t)
	s := newTestServer(t)
	add := doJSONReq(t, s.Handler(), http.MethodPost, "/api/sites", map[string]any{"base_url": upstream.URL, "adapter": "newapi", "account": "u1", "password": "pass123"})
	if add["ok"] != true {
		t.Fatalf("add failed: %+v", add)
	}
	id := int64(add["data"].(map[string]any)["site"].(map[string]any)["id"].(float64))
	// SQLite permits this malformed value. Priming still writes successfully,
	// but the subsequent view read must fail when scanning the numeric column.
	execAuditSQL(t, s, `CREATE TRIGGER corrupt_snapshot AFTER INSERT ON snapshots BEGIN UPDATE snapshots SET balance_cny='unreadable' WHERE id=NEW.id; END`)
	auditRequest(t, s, http.MethodPost, fmt.Sprintf("/api/sites/%d/login", id), nil, http.StatusInternalServerError)
	runs, err := s.mgr.Store().ListSyncRuns(context.Background(), 1)
	if err != nil || len(runs) != 1 || runs[0].Status != "success" {
		t.Fatalf("expected successful login before view read: %+v %v", runs, err)
	}
}
