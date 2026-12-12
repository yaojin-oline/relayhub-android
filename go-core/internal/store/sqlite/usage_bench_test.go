package sqlite

import "context"

import (
	"fmt"
	"path/filepath"
	"testing"

	"relayhub/internal/model"
)

// Simulates a small incremental sync after importing history for many sites.
func BenchmarkInsertUsageIncremental(b *testing.B) {
	st, err := Open(context.Background(), Options{Path: filepath.Join(b.TempDir(), "bench.db")})
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close(context.Background())
	var target int64
	for siteNum := 0; siteNum < 30; siteNum++ {
		site := &model.Site{BaseURL: "https://example.com", Account: fmt.Sprint(siteNum), CurrencyRate: 1, Status: "active"}
		if _, err := st.CreateSite(context.Background(), site); err != nil {
			b.Fatal(err)
		}
		target = site.ID
		records := make([]model.UsageRecord, 1000)
		for i := range records {
			records[i] = model.UsageRecord{ExtID: fmt.Sprint(i), TS: int64(i), Day: fmt.Sprintf("2026-11-%02d", i%30+1), Cost: 1, RawJSON: "{}"}
		}
		if _, err := st.InsertUsage(context.Background(), site.ID, records); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		records := []model.UsageRecord{{ExtID: fmt.Sprintf("new-%d", i), TS: 10000 + int64(i), Day: "2026-11-01", Cost: 1, RawJSON: "{}"}}
		if _, err := st.InsertUsage(context.Background(), target, records); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUsageDayAggregation(b *testing.B) {
	st, err := Open(context.Background(), Options{Path: filepath.Join(b.TempDir(), "bench.db")})
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close(context.Background())
	var target int64
	for siteNum := 0; siteNum < 30; siteNum++ {
		site := &model.Site{BaseURL: "https://example.com", Account: fmt.Sprint(siteNum), CurrencyRate: 1, Status: "active"}
		if _, err := st.CreateSite(context.Background(), site); err != nil {
			b.Fatal(err)
		}
		target = site.ID
		records := make([]model.UsageRecord, 1000)
		for i := range records {
			records[i] = model.UsageRecord{ExtID: fmt.Sprint(i), TS: int64(i), Day: fmt.Sprintf("2026-11-%02d", i%30+1), Cost: 1, RawJSON: "{}"}
		}
		if _, err := st.InsertUsage(context.Background(), site.ID, records); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var total float64
		if err := st.db.QueryRowContext(context.Background(), `SELECT COALESCE(SUM(cost),0) FROM usage_records WHERE site_id=? AND day=?`, target, "2026-11-01").Scan(&total); err != nil {
			b.Fatal(err)
		}
		if total != 34 {
			b.Fatalf("unexpected total: %v", total)
		}
	}
}
