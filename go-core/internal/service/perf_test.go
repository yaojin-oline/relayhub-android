package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	_ "relayhub/internal/store/sqlite"
	"testing"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/secure"
	"relayhub/internal/store"
)

func TestPlazaPerfSummary_UpstreamAndUsageFallback(t *testing.T) {
	now := time.Now().Unix()

	// Upstream 1: supports /api/perf-metrics/summary
	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/perf-metrics/summary":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"window_start": now - 86400,
					"window_end":   now,
					"models": []map[string]any{
						{
							"model_name":     "[OpenAI]gpt-image-2.6",
							"avg_latency_ms": 82340,
							"success_rate":   82.89,
							"avg_tps":        20.1,
						},
					},
					"recent_success_series": map[string]any{
						"[OpenAI]gpt-image-2.6": []map[string]any{
							{"ts": now - 7200, "success_rate": 100.0},
							{"ts": now - 3600, "success_rate": 75.0},
						},
					},
				},
			})
		case "/api/perf-metrics":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"model_name": "[OpenAI]gpt-image-2.6",
					"summary":    map[string]any{"avg_latency_ms": 82340, "success_rate": 82.89, "avg_tps": 20.1},
					"series":     []map[string]any{{"ts": now - 3600, "avg_ttft_ms": 0, "avg_latency_ms": 82340, "success_rate": 82.89, "avg_tps": 20.1}},
					"groups":     []map[string]any{{"group": "default", "avg_ttft_ms": 0, "avg_latency_ms": 82340, "success_rate": 82.89, "avg_tps": 20.1, "series": []any{}}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer up1.Close()

	// Upstream 2: older fork without /api/perf-metrics/summary (404), falls back to usage_records
	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer up2.Close()

	dir := t.TempDir()
	st, err := store.Open(context.Background(), store.Options{Path: dir + "/test.db"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	kr, err := secure.LoadKeyring(dir + "/secret.key")
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(context.Background(), st, kr, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	s1 := &model.Site{Name: "主站", BaseURL: up1.URL, Domain: "site1.local", Adapter: "newapi", Account: "a", CurrencyRate: 1, QuotaPerUnit: 500000, Status: "active"}
	s2 := &model.Site{Name: "备用站", BaseURL: up2.URL, Domain: "site2.local", Adapter: "newapi", Account: "b", CurrencyRate: 1, QuotaPerUnit: 500000, Status: "active"}
	if _, err := st.CreateSite(context.Background(), s1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSite(context.Background(), s2); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceModels(context.Background(), s1.ID, []model.ModelPrice{{SiteID: s1.ID, ModelName: "[OpenAI]gpt-image-2.6", PerCallPrice: 0.0035, QuotaType: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceModels(context.Background(), s2.ID, []model.ModelPrice{{SiteID: s2.ID, ModelName: "claude-sonnet-4", InputPrice: 3, OutputPrice: 15, QuotaType: 0}}); err != nil {
		t.Fatal(err)
	}

	// Insert usage_records with use_time + completion_tokens + frt for site 2
	raw2, _ := json.Marshal(map[string]any{
		"use_time":          10,
		"completion_tokens": 450,
		"other":             `{"frt":1000}`,
	})
	if _, err := st.InsertUsage(context.Background(), s2.ID, []model.UsageRecord{{
		SiteID: s2.ID, ExtID: "u-1", TS: now - 1800, Day: time.Unix(now-1800, 0).Format("2006-01-02"),
		Model: "claude-sonnet-4", CompletionTokens: 450, RawJSON: string(raw2),
	}}); err != nil {
		t.Fatal(err)
	}

	summary, err := mgr.PlazaPerfSummary(context.Background(), 24, []string{"gpt-image-2.6", "claude-sonnet-4"}, "")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]PlazaPerfModelSummary{}
	for _, m := range summary.Models {
		byName[m.ModelName] = m
	}

	gpt, ok := byName["gpt-image-2.6"]
	if !ok {
		t.Fatalf("missing gpt-image-2.6 in summary: %+v", summary.Models)
	}
	if gpt.SuccessRate == nil || *gpt.SuccessRate != 82.89 {
		t.Fatalf("unexpected gpt success rate: %+v", gpt.SuccessRate)
	}
	if gpt.AvgLatencyMs == nil || *gpt.AvgLatencyMs != 82340 {
		t.Fatalf("unexpected gpt latency: %+v", gpt.AvgLatencyMs)
	}
	if gpt.AvgTps == nil || *gpt.AvgTps != 20.1 {
		t.Fatalf("unexpected gpt tps: %+v", gpt.AvgTps)
	}
	if len(gpt.RecentSuccessSeries) != 2 {
		t.Fatalf("expected 2 recent success points, got %d", len(gpt.RecentSuccessSeries))
	}

	claude, ok := byName["claude-sonnet-4"]
	if !ok {
		t.Fatalf("missing claude-sonnet-4 usage_records fallback: %+v", summary.Models)
	}
	if claude.SuccessRate != nil {
		t.Fatalf("usage_records fallback must NOT fabricate success_rate, got %v", *claude.SuccessRate)
	}
	if claude.AvgLatencyMs == nil || *claude.AvgLatencyMs != 10000 {
		t.Fatalf("expected latency 10000ms from use_time=10, got %+v", claude.AvgLatencyMs)
	}
	// 450 tokens / (10s - 1s frt) = 50.0 t/s
	if claude.AvgTps == nil || *claude.AvgTps != 50.0 {
		t.Fatalf("expected tps 50.0, got %+v", claude.AvgTps)
	}

	// Verify PlazaPricing also includes usage-derived latency/tps
	pricing, err := mgr.PlazaPricing(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var foundClaude *PlazaPricingModel
	for i := range pricing.Data {
		if pricing.Data[i].ModelName == "claude-sonnet-4" {
			foundClaude = &pricing.Data[i]
		}
	}
	if foundClaude == nil || foundClaude.Perf == nil || foundClaude.Perf.AvgLatencyMs == nil || *foundClaude.Perf.AvgLatencyMs != 10000 {
		t.Fatalf("expected PlazaPricing model perf to include derived latency, got %+v", foundClaude)
	}
}
