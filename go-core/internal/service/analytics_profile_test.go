package service

import "context"

import (
	"fmt"
	"math"
	_ "relayhub/internal/store/sqlite"
	"testing"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/store"
)

func TestProfileWarningThreshold(t *testing.T) {
	st, err := store.Open(context.Background(), store.Options{Path: t.TempDir() + "/test.db"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	site := &model.Site{
		BaseURL: "https://test.example.com", Domain: "test.example.com",
		Account: "tester", CurrencyRate: 1, QuotaPerUnit: 500000, Status: "active",
	}
	if _, err := st.CreateSite(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 23, 12, 0, 0, 0, time.Local)
	for i := 0; i < 10; i++ {
		day := start.AddDate(0, 0, i)
		cost := 10.0
		if i == 8 {
			cost = 24.0 // 140% above baseline (10), ratio = 1.4 > 1.3 warning threshold
		}
		rec := model.UsageRecord{
			SiteID: site.ID, ExtID: fmt.Sprintf("log-%d", i), TS: day.Unix(),
			Day: day.Format("2006-01-02"), Model: "test-model", Cost: cost,
		}
		if _, err := st.InsertUsage(context.Background(), site.ID, []model.UsageRecord{rec}); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{store: st, settings: model.DefaultSettings()}
	profile, _, _, err := m.computeProfile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if profile.WarningDays < 1 {
		t.Fatalf("expected at least one warning day, got %d (events: %+v)", profile.WarningDays, profile.Events)
	}
	var warningFound bool
	for _, evt := range profile.Events {
		if evt.Level == "warning" {
			warningFound = true
			if evt.Category != "elevated" && evt.Category != "below_expected" {
				t.Fatalf("warning event should have elevated/below_expected category, got %s", evt.Category)
			}
		}
	}
	if !warningFound {
		t.Fatalf("expected at least one warning event (events: %+v)", profile.Events)
	}
}

func TestProfileTrendDetection(t *testing.T) {
	st, err := store.Open(context.Background(), store.Options{Path: t.TempDir() + "/test.db"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	site := &model.Site{
		BaseURL: "https://test.example.com", Domain: "test.example.com",
		Account: "tester", CurrencyRate: 1, QuotaPerUnit: 500000, Status: "active",
	}
	if _, err := st.CreateSite(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 23, 12, 0, 0, 0, time.Local)
	for i := 0; i < 14; i++ {
		day := start.AddDate(0, 0, i)
		cost := 10.0
		if i >= 7 && i <= 9 {
			cost = 11.0 + float64(i-7)*1.5 // stronger upward trend: 11.0, 12.5, 14.0
		}
		if i >= 10 {
			cost = 14.5 // stabilize after trend
		}
		rec := model.UsageRecord{
			SiteID: site.ID, ExtID: fmt.Sprintf("log-%d", i), TS: day.Unix(),
			Day: day.Format("2006-01-02"), Model: "test-model", Cost: cost,
		}
		if _, err := st.InsertUsage(context.Background(), site.ID, []model.UsageRecord{rec}); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{store: st, settings: model.DefaultSettings()}
	profile, _, _, err := m.computeProfile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Profile: ConsecutiveTrendUp=%d, ConsecutiveTrendDn=%d, TrendDetected=%v, TrendDirection=%s",
		profile.ConsecutiveTrendUp, profile.ConsecutiveTrendDn, profile.TrendDetected, profile.TrendDirection)
	for i, evt := range profile.Events {
		t.Logf("Event[%d]: Day=%s, Actual=%.1f, Expected=%.1f, Level=%s, Category=%s, Accepted=%v",
			i, evt.Day, evt.Actual, evt.Expected, evt.Level, evt.Category, evt.Accepted)
	}
	if profile.ConsecutiveTrendUp < 3 {
		t.Fatalf("expected consecutive trend up >= 3, got %d", profile.ConsecutiveTrendUp)
	}
	var trendFound bool
	for _, evt := range profile.Events {
		if evt.Category == "trend_up" || evt.Category == "trend_down" {
			trendFound = true
			break
		}
	}
	if !trendFound {
		t.Fatal("expected at least one trend event")
	}
}

func TestSiteWeightsComputation(t *testing.T) {
	// 模拟场景：3个站点，全局使用情况不同，某模型在各站点的使用也不同
	totalSiteRequests := map[int64]int64{
		1: 1000, // 用户最常用站点
		2: 500,  // 用户次常用站点
		3: 100,  // 用户不常用站点
	}
	modelSiteRequests := map[int64]int64{
		1: 50,  // 该模型在站点1上使用较少
		2: 200, // 该模型在站点2上使用最多
		3: 150, // 该模型在站点3上使用次多
	}

	weights := computeSiteWeights(totalSiteRequests, modelSiteRequests, 3)

	if len(weights) != 3 {
		t.Fatalf("expected 3 weights, got %d", len(weights))
	}

	// 验证权重总和为1（归一化）
	totalWeight := 0.0
	for _, w := range weights {
		totalWeight += w.weight
		t.Logf("Site %d: requests=%d, weight=%.4f, isTopSite=%v, isTopModel=%v",
			w.siteID, w.requests, w.weight, w.isTopSite, w.isTopModel)
	}
	if math.Abs(totalWeight-1.0) > 0.0001 {
		t.Fatalf("weights should sum to 1, got %.6f", totalWeight)
	}

	// 验证站点2（模型最常用且用户次常用）应该获得最高权重
	weightMap := map[int64]float64{}
	for _, w := range weights {
		weightMap[w.siteID] = w.weight
	}
	if weightMap[2] <= weightMap[1] || weightMap[2] <= weightMap[3] {
		t.Fatalf("site 2 should have highest weight, got weights: %v", weightMap)
	}
}

func TestAggregatePerf(t *testing.T) {
	weights := []siteWeight{
		{siteID: 1, requests: 100, weight: 0.5, isTopSite: true, isTopModel: true},
		{siteID: 2, requests: 50, weight: 0.3, isTopSite: false, isTopModel: false},
		{siteID: 3, requests: 50, weight: 0.2, isTopSite: false, isTopModel: false},
	}

	sitePerfs := map[int64]*usagePerfAgg{
		1: {
			requests30d:    100,
			compTokens30d:  50000,
			compSamples30d: 100,
			latSumMs30d:    200000,
			latSamples30d:  100,
			tpsTokens30d:   50000,
			tpsGenMs30d:    10000,
			latSumMs24h:    18000,
			latSamples24h:  10,
			tpsTokens24h:   5000,
			tpsGenMs24h:    1000,
			lastUsedAt:     1000,
		},
		2: {
			requests30d:    50,
			compTokens30d:  30000,
			compSamples30d: 50,
			latSumMs30d:    150000,
			latSamples30d:  50,
			tpsTokens30d:   30000,
			tpsGenMs30d:    6000,
			latSumMs24h:    9000,
			latSamples24h:  5,
			tpsTokens24h:   3000,
			tpsGenMs24h:    600,
			lastUsedAt:     2000,
		},
		3: {
			requests30d:    50,
			compTokens30d:  20000,
			compSamples30d: 50,
			latSumMs30d:    100000,
			latSamples30d:  50,
			tpsTokens30d:   20000,
			tpsGenMs30d:    4000,
			latSumMs24h:    4500,
			latSamples24h:  5,
			tpsTokens24h:   2000,
			tpsGenMs24h:    400,
			lastUsedAt:     1500,
		},
	}

	perf := aggregatePerf(weights, sitePerfs)
	if perf == nil {
		t.Fatal("aggregatePerf returned nil")
	}

	// 验证请求数（应该是总和）
	if perf.Requests30d != 200 {
		t.Fatalf("expected Requests30d=200, got %d", perf.Requests30d)
	}

	// 验证LastUsedAt（应该是最大值）
	if perf.LastUsedAt != 2000 {
		t.Fatalf("expected LastUsedAt=2000, got %d", perf.LastUsedAt)
	}

	// 验证ActiveSites
	if perf.ActiveSites != 3 {
		t.Fatalf("expected ActiveSites=3, got %d", perf.ActiveSites)
	}

	// 验证平均输出tokens（应该是加权平均）
	// site1: 500 tokens/req * 0.5 = 250
	// site2: 600 tokens/req * 0.3 = 180
	// site3: 400 tokens/req * 0.2 = 80
	// weighted avg = (250 + 180 + 80) / 1.0 = 510
	if perf.AvgOutputTokens == nil {
		t.Fatal("AvgOutputTokens should not be nil")
	}
	expectedAvgTokens := int64(510)
	if *perf.AvgOutputTokens != expectedAvgTokens {
		t.Fatalf("expected AvgOutputTokens=%d, got %d", expectedAvgTokens, *perf.AvgOutputTokens)
	}

	// 验证平均延迟（加权平均）
	// site1: 2000ms * 0.5 = 1000
	// site2: 3000ms * 0.3 = 900
	// site3: 2000ms * 0.2 = 400
	// weighted avg = 2300ms
	if perf.AvgLatencyMs == nil {
		t.Fatal("AvgLatencyMs should not be nil")
	}
	if *perf.AvgLatencyMs != 2300 {
		t.Fatalf("expected AvgLatencyMs=2300, got %d", *perf.AvgLatencyMs)
	}

	// 验证P50和P95延迟
	if perf.P50LatencyMs == nil || perf.P95LatencyMs == nil {
		t.Fatal("P50LatencyMs and P95LatencyMs should not be nil")
	}
	t.Logf("P50LatencyMs=%d, P95LatencyMs=%d", *perf.P50LatencyMs, *perf.P95LatencyMs)

	// 验证TPS（加权平均）
	if perf.AvgTps == nil {
		t.Fatal("AvgTps should not be nil")
	}
	t.Logf("AvgTps=%.2f", *perf.AvgTps)

	// 验证24小时数据（权重更高）
	if perf.AvgLatencyMs24h == nil {
		t.Fatal("AvgLatencyMs24h should not be nil")
	}
	t.Logf("AvgLatencyMs24h=%d", *perf.AvgLatencyMs24h)

	if perf.AvgTps24h == nil {
		t.Fatal("AvgTps24h should not be nil")
	}
	t.Logf("AvgTps24h=%.2f", *perf.AvgTps24h)

	if perf.BestSite == nil {
		t.Fatal("BestSite should not be nil")
	}
	t.Logf("BestSite=%d", *perf.BestSite)
}
