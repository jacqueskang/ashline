package pricing

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-12
}

func TestEstimateCost_KnownModelsAndCaching(t *testing.T) {
	// gpt-4.1-mini: input $0.40/M, cached $0.10/M, output $1.60/M
	// uncached_in = 1,000,000 - 400,000 = 600,000 -> 0.6 * 0.40 = 0.24
	// cached = 400,000 -> 0.4 * 0.10 = 0.04
	// out = 250,000 -> 0.25 * 1.60 = 0.40
	// total = 0.68
	cost, priced := EstimateCost("gpt-4.1-mini", 1_000_000, 250_000, 400_000)
	if !priced {
		t.Fatalf("expected gpt-4.1-mini to be priced")
	}
	if !almostEqual(cost, 0.68) {
		t.Fatalf("expected cost 0.68, got %.12f", cost)
	}

	// claude-sonnet-4-5: input $3.00/M, cached $0.30/M, output $15.00/M
	cost, priced = EstimateCost("claude-sonnet-4-5", 1_000_000, 100_000, 500_000)
	if !priced {
		t.Fatalf("expected claude-sonnet-4-5 to be priced")
	}
	want := 0.5*3.00 + 0.5*0.30 + 0.1*15.00
	if !almostEqual(cost, want) {
		t.Fatalf("expected cost %.12f, got %.12f", want, cost)
	}
}

func TestEstimateCost_ClampsCachedAboveTokensIn(t *testing.T) {
	// When tokens_cached > tokens_in, clamp cached to tokens_in so uncached_in is 0.
	// gpt-4o: cached $1.25/M, output $10.00/M
	cost, priced := EstimateCost("gpt-4o", 1_000_000, 100_000, 2_000_000)
	if !priced {
		t.Fatalf("expected gpt-4o to be priced")
	}
	want := 1.0*1.25 + 0.1*10.00
	if !almostEqual(cost, want) {
		t.Fatalf("expected clamped cost %.12f, got %.12f", want, cost)
	}
}

func TestEstimateCost_UnknownModel(t *testing.T) {
	cost, priced := EstimateCost("unknown-experimental-model", 100_000, 50_000, 0)
	if priced {
		t.Fatalf("expected unknown model to return priced=false")
	}
	if cost != 0 {
		t.Fatalf("expected unknown model cost=0, got %f", cost)
	}
}

func TestEstimateCost_AllRequiredFallbackModelsPresent(t *testing.T) {
	required := []string{
		"gpt-4.1",
		"gpt-4.1-mini",
		"gpt-4.1-nano",
		"gpt-4o",
		"gpt-4o-mini",
		"o3-mini",
		"claude-sonnet-4-5",
	}
	for _, m := range required {
		if _, ok := EstimateCost(m, 1000, 500, 200); !ok {
			t.Errorf("expected fallback price for model %q", m)
		}
	}
}

func TestEstimateCostWithPackDetailed_CacheWrite(t *testing.T) {
	// claude-3-5-haiku-20241022: in $0.80, cached $0.08, cache_write $1.00, out $4.00
	// tokens_in = 1,000,000 (250k uncached + 500k cached + 250k cache_write)
	cost, priced := EstimateCostWithPackDetailed(nil, "claude-3-5-haiku-20241022", 1_000_000, 250_000, 500_000, 250_000)
	if !priced {
		t.Fatalf("expected claude-3-5-haiku-20241022 to be priced")
	}
	want := 0.25*0.80 + 0.50*0.08 + 0.25*1.00 + 0.25*4.00
	if !almostEqual(cost, want) {
		t.Fatalf("expected %.12f, got %.12f", want, cost)
	}

	if got := StaticFallbackPrices["claude-3-5-haiku-20241022"].CacheWritePer1M; !almostEqual(got, 1.00) {
		t.Fatalf("expected StaticFallbackPrices cache write 1.00, got %.12f", got)
	}
}
