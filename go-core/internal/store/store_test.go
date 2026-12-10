package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"relayhub/internal/model"
)

func TestGetLogCursorRejectsCorruptSlices(t *testing.T) {
	st := testStore(t)
	site := testSite(t, st, "cursor")
	if err := st.SaveLogCursor(&model.LogCursor{SiteID: site.ID, WatermarkTS: 123}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE log_cursors SET pending_slices_json='[{broken' WHERE site_id=?`, site.ID); err != nil {
		t.Fatal(err)
	}
	_, err := st.GetLogCursor(site.ID)
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) || !strings.Contains(err.Error(), "日志游标") {
		t.Fatalf("corrupt cursor accepted: %v", err)
	}
}

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestModelSquareIntervalDefaultsForStoredSettings(t *testing.T) {
	st := testStore(t)
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{`{"sync_interval_minutes":17}`, 5},
		{`{"model_square_interval_minutes":0}`, 5},
		{`{"model_square_interval_minutes":-1}`, 5},
		{`{"model_square_interval_minutes":1441}`, 1440},
		{`{"model_square_interval_minutes":9}`, 9},
	} {
		if err := st.SetKV("app_settings", tc.raw); err != nil {
			t.Fatal(err)
		}
		settings, err := st.GetSettings()
		if err != nil || settings.ModelSquareIntervalMinutes != tc.want {
			t.Fatalf("raw=%s interval=%d err=%v", tc.raw, settings.ModelSquareIntervalMinutes, err)
		}
	}
}

func testSite(t *testing.T, st *Store, account string) *model.Site {
	t.Helper()
	site := &model.Site{BaseURL: "https://example.com", Account: account, CurrencyRate: 1, QuotaPerUnit: 500000, Status: "active"}
	if _, err := st.CreateSite(site); err != nil {
		t.Fatal(err)
	}
	return site
}

func TestOpenEscapesDatabasePath(t *testing.T) {
	filename := "db ?mode=ro#中转站.sqlite"
	if runtime.GOOS == "windows" {
		filename = "db #中转站.sqlite" // '?' is not a valid Windows filename.
	}
	path := filepath.Join(t.TempDir(), filename)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetKV("test", "persisted"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got, _ := st.GetKV("test"); got != "persisted" {
		t.Fatalf("wrong database reopened: %q", got)
	}
}

func TestLatestSnapshotsAndStableLogPagination(t *testing.T) {
	st := testStore(t)
	site := testSite(t, st, "one")
	other := testSite(t, st, "two")
	for _, snap := range []model.Snapshot{
		{SiteID: site.ID, TS: "2026-12-09T00:00:00Z", Balance: 1},
		{SiteID: other.ID, TS: "2026-12-09T00:00:00Z", Balance: 99},
		{SiteID: site.ID, TS: "2026-12-09T00:00:00Z", Balance: 2},
	} {
		if err := st.InsertSnapshot(&snap); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := st.LatestSnapshot(site.ID)
	if err != nil || latest == nil || latest.Balance != 2 {
		t.Fatalf("bad latest snapshot: %+v %v", latest, err)
	}
	all, err := st.LatestSnapshots()
	if err != nil || len(all) != 2 || all[site.ID].ID != latest.ID {
		t.Fatalf("snapshot queries disagree: %+v %v", all, err)
	}
	missing, err := st.LatestSnapshot(999)
	if err != nil || missing != nil {
		t.Fatalf("missing site snapshot: %+v %v", missing, err)
	}
	records := []model.UsageRecord{}
	for i := range 4 {
		records = append(records, model.UsageRecord{ExtID: fmt.Sprint(i), TS: 100, Day: "2026-12-09", Cost: 1, RawJSON: "{}"})
	}
	if _, err := st.InsertUsage(site.ID, records); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for p := 1; p <= 2; p++ {
		logs, total, err := st.Logs(model.LogFilter{Page: p, Size: 2})
		if err != nil || total != 4 || len(logs) != 2 {
			t.Fatalf("bad logs: %+v %d %v", logs, total, err)
		}
		for _, log := range logs {
			ids = append(ids, log.ID)
		}
	}
	for i, id := range ids {
		if id != int64(4-i) {
			t.Fatalf("unstable page ordering: %v", ids)
		}
	}
	logs, total, err := st.Logs(model.LogFilter{Page: math.MaxInt, Size: 2})
	if err != nil || total != 4 || len(logs) != 0 {
		t.Fatalf("huge page wrapped offset: %+v %d %v", logs, total, err)
	}
}

func TestDeleteSiteRollsBackAllChanges(t *testing.T) {
	st := testStore(t)
	site := testSite(t, st, "alice")
	if _, err := st.StartSyncRun("sync", &site.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`CREATE TRIGGER refuse_delete BEFORE DELETE ON sites BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSite(site.ID); err == nil {
		t.Fatal("expected deletion to fail")
	}
	runs, err := st.ListSyncRuns(10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("partial deletion: %+v %v", runs, err)
	}
	if _, err := st.db.Exec(`DROP TRIGGER refuse_delete`); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSite(site.ID); err != nil {
		t.Fatal(err)
	}
	runs, err = st.ListSyncRuns(10)
	if err != nil || len(runs) != 0 {
		t.Fatalf("sync runs not deleted: %+v %v", runs, err)
	}
}

func TestUsageAggregationUsesSiteDayIndex(t *testing.T) {
	st := testStore(t)
	rows, err := st.db.Query(`EXPLAIN QUERY PLAN SELECT SUM(cost) FROM usage_records WHERE site_id=? AND day=?`, 1, "2026-12-09")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "idx_usage_site_day") {
		t.Fatalf("aggregation lacks compound index: %s", plan)
	}
}

func TestDomainOfHandlesIPv6AndPorts(t *testing.T) {
	for raw, want := range map[string]string{"https://[::1]:8787/base": "::1", "https://EXAMPLE.com:8443/base": "example.com", "example.com:8787": "example.com"} {
		if got := DomainOf(raw); got != want {
			t.Errorf("DomainOf(%q)=%q, want %q", raw, got, want)
		}
	}
}

func TestConcurrentUsageInserts(t *testing.T) {
	st := testStore(t)
	const workers = 4
	sites := make([]*model.Site, workers)
	for i := range sites {
		sites[i] = testSite(t, st, fmt.Sprint(i))
	}
	start := make(chan struct{})
	errors := make(chan error, workers)
	var wg sync.WaitGroup
	for _, site := range sites {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := range 20 {
				record := model.UsageRecord{ExtID: fmt.Sprint(i), RequestID: fmt.Sprint(i), Day: "2026-12-09", Cost: 1, RawJSON: "{}"}
				if _, err := st.InsertUsage(site.ID, []model.UsageRecord{record}); err != nil {
					errors <- err
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Errorf("concurrent insert failed: %v", err)
	}
	cost, err := st.SumCost("2026-12-09", "2026-12-09")
	if err != nil || cost != workers*20 {
		t.Fatalf("incomplete concurrent inserts: cost=%v err=%v", cost, err)
	}
}
