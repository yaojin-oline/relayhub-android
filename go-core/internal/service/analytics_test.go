package service

import "context"

import (
	"fmt"
	_ "relayhub/internal/store/sqlite"
	"testing"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/store"
)

func TestProfileBaselineAndOutlier(t *testing.T) {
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
	if start.Weekday() != time.Monday {
		t.Fatalf("test fixture must start on Monday, got %v", start.Weekday())
	}
	for i := 0; i < 14; i++ {
		day := start.AddDate(0, 0, i)
		cost := 10.0
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			cost = 20
		}
		if i == 7 {
			cost = 1000 // outlier: 99x above the weekday baseline
		}
		rec := model.UsageRecord{
			SiteID: site.ID, ExtID: fmt.Sprintf("log-%d", i), TS: day.Unix(),
			Day: day.Format("2006-01-02"), Model: "test-model", Cost: cost,
		}
		if _, err := st.InsertUsage(context.Background(), site.ID, []model.UsageRecord{rec}); err != nil {
			t.Fatal(err)
		}
	}
	settings := model.DefaultSettings()
	m := &Manager{store: st, settings: settings}
	profile, days, _, err := m.computeProfile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if profile.WarmingUp {
		t.Fatal("profile should not be warming up after 14 days")
	}
	if profile.BaselineWeekday < 9.99 || profile.BaselineWeekday > 10.01 {
		t.Fatalf("baseline weekday = %v", profile.BaselineWeekday)
	}
	if profile.BaselineWeekend < 19.99 || profile.BaselineWeekend > 20.01 {
		t.Fatalf("baseline weekend = %v", profile.BaselineWeekend)
	}
	if profile.Version != 2 {
		t.Fatalf("profile version = %d, want 2", profile.Version)
	}
	if profile.BaselineStdDev == 0 {
		t.Fatal("baseline std dev should be calculated")
	}
	if len(days) != 14 {
		t.Fatalf("expected 14 days, got %d", len(days))
	}
	outlier := days[7]
	if outlier.Accepted {
		t.Fatalf("outlier day should be rejected: %+v", outlier)
	}
	if profile.RejectedDays < 1 {
		t.Fatalf("expected at least one rejected day, got %d", profile.RejectedDays)
	}
	if profile.AcceptedDays < 1 {
		t.Fatalf("expected accepted days, got %d", profile.AcceptedDays)
	}
	if profile.Recent7Actual <= 0 {
		t.Fatalf("recent 7 actual should be positive")
	}
	var criticalFound bool
	for _, evt := range profile.Events {
		if evt.Level == "critical" {
			criticalFound = true
			if evt.Category != "spike" && evt.Category != "drop" {
				t.Fatalf("critical event should have spike/drop category, got %s", evt.Category)
			}
		}
	}
	if !criticalFound {
		t.Fatal("expected at least one critical event")
	}
}

func TestProfileSkipsDaysWithoutLogData(t *testing.T) {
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
		if i == 8 {
			continue // simulated missing log day after the 7-day baseline
		}
		day := start.AddDate(0, 0, i)
		cost := 10.0
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			cost = 20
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
	profile, days, _, err := m.computeProfile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if profile.BaselineWeekday < 9.99 || profile.BaselineWeekday > 10.01 {
		t.Fatalf("baseline weekday = %v", profile.BaselineWeekday)
	}
	var missing *ProfileDay
	for i := range days {
		if days[i].Day == start.AddDate(0, 0, 8).Format("2006-01-02") {
			missing = &days[i]
		}
	}
	if missing == nil || !missing.NoData {
		t.Fatalf("missing day should be marked no_data: %+v", missing)
	}
	if missing.Accepted {
		t.Fatalf("missing day must not be accepted into the profile")
	}
	if profile.AcceptedDays != 6 {
		t.Fatalf("accepted days = %d, want 6 observed post-baseline days", profile.AcceptedDays)
	}
}
