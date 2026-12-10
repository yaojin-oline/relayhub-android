package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/netx"
)

func TestNewAPISyntheticDisplayIDsDeduplication(t *testing.T) {
	var call atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := call.Add(1)
		if n == 1 {
			// Query 1: B (ts=1000) and A (ts=900) get display ids 1, 2.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"total": 2,
					"items": []map[string]any{
						{"id": 1, "created_at": 1000, "model_name": "gpt-4o", "quota": 100, "prompt_tokens": 10, "completion_tokens": 5, "request_id": "req-B"},
						{"id": 2, "created_at": 900, "model_name": "gpt-4o", "quota": 200, "prompt_tokens": 20, "completion_tokens": 10, "request_id": "req-A"},
					},
				},
			})
			return
		}
		// Query 2: new log C arrives, shifting B and A to display ids 2, 3!
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"total": 3,
				"items": []map[string]any{
					{"id": 1, "created_at": 1050, "model_name": "gpt-4o", "quota": 300, "prompt_tokens": 30, "completion_tokens": 15, "request_id": "req-C"},
					{"id": 2, "created_at": 1000, "model_name": "gpt-4o", "quota": 100, "prompt_tokens": 10, "completion_tokens": 5, "request_id": "req-B"},
					{"id": 3, "created_at": 900, "model_name": "gpt-4o", "quota": 200, "prompt_tokens": 20, "completion_tokens": 10, "request_id": "req-A"},
				},
			},
		})
	}))
	defer srv.Close()

	client, err := netx.New(srv.URL, model.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	a := NewNewAPI(client, &model.Site{BaseURL: srv.URL, QuotaPerUnit: 500000}, model.DefaultSettings(), Rule{})
	a.LogPageDelay = time.Millisecond

	res1, err := a.FetchLogWindow(context.Background(), LogWindowRequest{Since: 800, Until: 1100, PageSize: 100, MaxPages: 5})
	if err != nil {
		t.Fatalf("first fetch failed: %v", err)
	}
	res2, err := a.FetchLogWindow(context.Background(), LogWindowRequest{Since: 800, Until: 1100, PageSize: 100, MaxPages: 5})
	if err != nil {
		t.Fatalf("second fetch failed: %v", err)
	}
	if len(res1.Entries) != 2 || len(res2.Entries) != 3 {
		t.Fatalf("unexpected entry counts: %d, %d", len(res1.Entries), len(res2.Entries))
	}
	// B and A must have identical ExtIDs despite synthetic display ID shifting.
	if res1.Entries[0].ExtID != res2.Entries[1].ExtID || res1.Entries[1].ExtID != res2.Entries[2].ExtID {
		t.Fatalf("unstable ExtID across synthetic ID shift: first=%v second=%v", res1.Entries, res2.Entries)
	}
	if res2.Entries[0].ExtID == res2.Entries[1].ExtID {
		t.Fatalf("new log C collided with B: %q", res2.Entries[0].ExtID)
	}
}

func TestNewAPISameSecondEmptyRequestIDStable(t *testing.T) {
	items1 := []any{
		map[string]any{"id": 1, "created_at": 2000, "model_name": "gpt-4o", "quota": 100, "prompt_tokens": 10, "completion_tokens": 5},
	}
	items2 := []any{
		map[string]any{"id": 1, "created_at": 2000, "model_name": "gpt-4o", "quota": 100, "prompt_tokens": 10, "completion_tokens": 5},
		map[string]any{"id": 2, "created_at": 2000, "model_name": "gpt-4o", "quota": 100, "prompt_tokens": 10, "completion_tokens": 5},
	}
	e1 := parseNewAPILogItems(items1, true, 500000, map[string]int{})
	e2 := parseNewAPILogItems(items2, true, 500000, map[string]int{})
	if len(e1) != 1 || len(e2) != 2 {
		t.Fatalf("unexpected parsed lengths: %d %d", len(e1), len(e2))
	}
	if e2[0].ExtID == e2[1].ExtID {
		t.Fatalf("identical same-second items collided: %q", e2[0].ExtID)
	}
	// Oldest item (index 1 in desc list) must keep the same ExtID as items1[0].
	if e2[1].ExtID != e1[0].ExtID {
		t.Fatalf("existing same-second item ExtID changed: old=%q new=%q", e1[0].ExtID, e2[1].ExtID)
	}
}

func TestNewAPI429RetryAndPartialProgress(t *testing.T) {
	var pageCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := pageCalls.Add(1)
		p := r.URL.Query().Get("p")
		if p == "1" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"total": 4,
					"items": []map[string]any{
						{"id": 1, "created_at": 5000, "model_name": "gpt-4o", "quota": 100, "request_id": "r1"},
						{"id": 2, "created_at": 4500, "model_name": "gpt-4o", "quota": 100, "request_id": "r2"},
					},
				},
			})
			return
		}
		// Page 2 returns 429 with long Retry-After so adapter returns partial progress + 429 error.
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = n
	}))
	defer srv.Close()

	client, err := netx.New(srv.URL, model.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	a := NewNewAPI(client, &model.Site{BaseURL: srv.URL, QuotaPerUnit: 500000}, model.DefaultSettings(), Rule{})
	a.LogPageDelay = time.Millisecond
	a.LogBackoffBase = 5 * time.Millisecond
	a.LogMaxWait429 = 20 * time.Millisecond

	res, fetchErr := a.FetchLogWindow(context.Background(), LogWindowRequest{
		Since: 1000, Until: 6000, PageSize: 2, MaxPages: 5,
	})
	var ne *netx.Error
	if !errors.As(fetchErr, &ne) || !ne.IsRateLimited() {
		t.Fatalf("expected 429 rate-limit error, got %v", fetchErr)
	}
	if res == nil || len(res.Entries) != 2 {
		t.Fatalf("expected 2 partial entries from page 1 preserved, got %+v", res)
	}
	if res.NextEndTS != 4500 || res.NextPage != 1 {
		t.Fatalf("expected resume cursor narrowed to MinTS=4500 page=1, got end=%d page=%d", res.NextEndTS, res.NextPage)
	}
}

func TestSub2APIEnvelope429StringCodeAndEarlyStop(t *testing.T) {
	var calls atomic.Int32
	now := time.Now().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Query().Get("timezone") != "UTC" || r.URL.Query().Get("sort_order") != "desc" {
			t.Errorf("expected timezone=UTC and sort_order=desc, got %s", r.URL.RawQuery)
		}
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    "RATE_LIMITED",
				"message": "Too many requests",
			})
			return
		}
		page := r.URL.Query().Get("page")
		if page == "1" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"total": 4,
					"pages": 2,
					"items": []map[string]any{
						{"id": 202, "created_at": time.Unix(now-30, 0).UTC().Format(time.RFC3339), "model": "claude-sonnet-4", "actual_cost": 0.2, "request_id": "sr-202"},
						{"id": 201, "created_at": time.Unix(now-1200, 0).UTC().Format(time.RFC3339), "model": "claude-sonnet-4", "actual_cost": 0.1, "request_id": "sr-201"},
					},
				},
			})
			return
		}
		t.Fatalf("unexpected fetch of page %s after early-stop threshold", page)
	}))
	defer srv.Close()

	client, err := netx.New(srv.URL, model.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	a := NewSub2API(client, &model.Site{BaseURL: srv.URL}, model.DefaultSettings(), Rule{})
	a.LogPageDelay = time.Millisecond
	a.LogBackoffBase = 5 * time.Millisecond
	a.LogMaxWait429 = 200 * time.Millisecond

	res, fetchErr := a.FetchLogWindow(context.Background(), LogWindowRequest{
		Since:    now - 600,
		Until:    now + 60,
		PageSize: 2,
		MaxPages: 5,
	})
	if fetchErr != nil {
		t.Fatalf("expected 429 retry to succeed, got %v", fetchErr)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 1 retry after 429 and early stop on page 1, got %d calls", calls.Load())
	}
	if len(res.Entries) != 1 || res.Entries[0].ExtID != "202" {
		t.Fatalf("expected only in-window item 202, got %+v", res.Entries)
	}
	if res.HasMore {
		t.Fatalf("expected HasMore=false after early stop below Since-60")
	}

	// Verify string code UNAUTHORIZED maps to ErrUnauthorized.
	if _, envErr := a.envelope(map[string]any{"code": "UNAUTHORIZED", "message": "expired"}); !errors.Is(envErr, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for string code, got %v", envErr)
	}
	_ = fmt.Sprintf("verified %d entries", len(res.Entries))
}
