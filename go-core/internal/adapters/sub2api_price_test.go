package adapters

import (
	"math"
	"testing"
)

func TestSub2APIMarketPriceConvertsPerTokenToPerMillion(t *testing.T) {
	entry, ok := sub2apiMarketPrice("claude-sonnet-4", map[string]any{
		"input_price":  3e-6,
		"output_price": 15e-6,
	}, 1, "{}")
	if !ok {
		t.Fatal("expected priced model")
	}
	if math.Abs(entry.InputPrice-3) > 1e-9 {
		t.Fatalf("input = %v, want 3 (site currency / 1M)", entry.InputPrice)
	}
	if math.Abs(entry.OutputPrice-15) > 1e-9 {
		t.Fatalf("output = %v, want 15", entry.OutputPrice)
	}
	if entry.QuotaType != 0 {
		t.Fatalf("quota type = %d, want token billing", entry.QuotaType)
	}
}

func TestSub2APIMarketPriceAppliesGroupRateToPerCall(t *testing.T) {
	entry, ok := sub2apiMarketPrice("gpt-image-1", map[string]any{
		"per_request_price": 0.04,
	}, 2, "{}")
	if !ok {
		t.Fatal("expected per-call model")
	}
	if math.Abs(entry.PerCallPrice-0.08) > 1e-9 {
		t.Fatalf("per-call = %v, want 0.08 after group rate", entry.PerCallPrice)
	}
	if entry.QuotaType != 1 {
		t.Fatalf("quota type = %d, want per-call billing", entry.QuotaType)
	}
}

func TestSub2APIMarketPriceSkipsFreeModel(t *testing.T) {
	if _, ok := sub2apiMarketPrice("free", map[string]any{}, 1, "{}"); ok {
		t.Fatal("free model without pricing should be skipped")
	}
}
