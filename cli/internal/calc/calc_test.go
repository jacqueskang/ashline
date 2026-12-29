package calc

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
)

func price(v float64) *float64 { return &v }

func almostEqual(a, b float64) bool { return math.Abs(a-b) < 1e-12 }

func testPack(models map[string]intel.ModelSpec) *intel.Pack {
	return &intel.Pack{Currency: "USD", PackVersion: "test", GeneratedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Models: models}
}

func TestEvaluateBreakdownAndCacheFallback(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"cached": {Provider: "openai", InputPer1M: 10, OutputPer1M: 20, CachedInputPer1M: price(2), SupportsPromptCaching: true},
		"plain":  {Provider: "plain", InputPer1M: 10, OutputPer1M: 20, CachedInputPer1M: price(1), SupportsPromptCaching: false},
	})
	got, err := Evaluate(pack, Request{Model: "cached", Calls: 2, AvgIn: 1000, AvgOut: 100, CachePct: 50})
	if err != nil {
		t.Fatal(err)
	}
	if got.Breakdown.TotalIn != 2000 || got.Breakdown.TotalOut != 200 || got.Breakdown.UncachedUSD != 0.01 || got.Breakdown.CachedUSD != 0.002 || got.Breakdown.OutputUSD != 0.004 || got.Breakdown.TotalUSD != 0.016 {
		t.Fatalf("unexpected detailed cost breakdown: %+v", got.Breakdown)
	}
	got, err = Evaluate(pack, Request{Model: "plain", Calls: 2, AvgIn: 1000, AvgOut: 100, CachePct: 50})
	if err != nil {
		t.Fatal(err)
	}
	if got.Breakdown.CachedUSD != 0 || got.Breakdown.TotalUSD != 0.024 {
		t.Fatalf("unsupported cache must fall back to uncached input pricing: %+v", got.Breakdown)
	}
	got, err = Evaluate(pack, Request{Model: "cached", Calls: 1, AvgIn: math.MaxInt64, AvgOut: 0, CachePct: 50})
	if err != nil {
		t.Fatal(err)
	}
	if got.Breakdown.TotalIn != math.MaxInt64 || got.Breakdown.CachedUSD <= 0 || got.Breakdown.UncachedUSD < 0 {
		t.Fatalf("cached token calculations overflowed: %+v", got.Breakdown)
	}
	zeroBaseline, err := Evaluate(pack, Request{Model: "cached", Calls: 0, AvgIn: 1000, AvgOut: 0})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range zeroBaseline.ProviderComparison {
		if row.DiffUSD != nil {
			t.Fatalf("zero-current-cost comparison should not produce a misleading diff: %+v", row)
		}
	}
}

func TestEvaluateLongContextTierUsesAverageRequestInput(t *testing.T) {
	threshold := int64(100)
	longInput, longOutput := 3.0, 5.0
	pack := testPack(map[string]intel.ModelSpec{
		"long-model": {
			Provider: "openai", InputPer1M: 1, OutputPer1M: 2,
			LongContextThresholdTokens: &threshold,
			LongContextInputPer1M:      &longInput, LongContextOutputPer1M: &longOutput,
		},
	})
	threshold = 1_000_000
	above, err := Evaluate(pack, Request{Model: "long-model", Calls: 5, AvgIn: threshold + 1, AvgOut: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !almostEqual(above.Breakdown.UncachedUSD, float64((threshold+1)*3*5)/1_000_000.0) ||
		!almostEqual(above.Breakdown.OutputUSD, 10*5*5/1_000_000.0) ||
		!almostEqual(above.Breakdown.TotalUSD, 15.000265) {
		t.Fatalf("above-threshold workload used incorrect tier rates: %+v", above.Breakdown)
	}
	foundCliff := false
	for _, rec := range above.TierOne {
		foundCliff = foundCliff || rec.RuleID == recommend.RuleLongContextTierCliff
	}
	if !foundCliff {
		t.Fatalf("expected long-context tier cliff in calculator output: %+v", above.TierOne)
	}

	equal, err := Evaluate(pack, Request{Model: "long-model", Calls: 5, AvgIn: threshold, AvgOut: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !almostEqual(equal.Breakdown.TotalUSD, 5.0001) {
		t.Fatalf("input equal to threshold must use base rates: %+v", equal.Breakdown)
	}
}

func TestEvaluateRecommendationsAndDeprecatedMigration(t *testing.T) {
	pack := intel.Embedded()
	got, err := Evaluate(pack, Request{Model: "gpt-4o-mini", Calls: 20, AvgIn: 1000, AvgOut: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range got.TierOne {
		if rec.RuleID == recommend.RuleDeprecatedModel {
			return
		}
	}
	t.Fatal("expected deprecated_model migration recommendation for gpt-4o-mini")
}

func TestEvaluateCacheMinimumAndHardCapabilityFilters(t *testing.T) {
	minCache, maxContext := int64(2048), int64(4096)
	pack := testPack(map[string]intel.ModelSpec{
		"source": {
			Provider: "source", Tier: "flagship", InputPer1M: 10, OutputPer1M: 20,
			SupportsPromptCaching: true, CachedInputPer1M: price(1), MinCacheTokens: &minCache,
			SupportsToolCalling: true, SupportsStructuredOutputs: true,
			DowngradeCandidates: []string{"candidate"},
		},
		"candidate": {
			Provider: "source", Tier: "mini", InputPer1M: 1, OutputPer1M: 2,
			MaxContextTokens: &maxContext,
		},
	})
	belowMin, err := Evaluate(pack, Request{Model: "source", Calls: 20, AvgIn: 1000, AvgOut: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range belowMin.TierOne {
		if rec.RuleID == recommend.RulePromptCaching {
			t.Fatal("must not suggest cache below min_cache_tokens")
		}
	}
	for _, rec := range belowMin.TierTwo {
		if rec.RuleID == recommend.RuleDowngradeCandidate {
			t.Fatal("must exclude candidate missing required tool/structured output capabilities")
		}
	}

	compatible := pack.Models["candidate"]
	compatible.SupportsToolCalling, compatible.SupportsStructuredOutputs = true, true
	pack.Models["candidate"] = compatible
	aboveMin, err := Evaluate(pack, Request{Model: "source", Calls: 20, AvgIn: 3000, AvgOut: 100})
	if err != nil {
		t.Fatal(err)
	}
	var cacheRec, downgrade bool
	for _, rec := range aboveMin.TierOne {
		cacheRec = cacheRec || rec.RuleID == recommend.RulePromptCaching
	}
	for _, rec := range aboveMin.TierTwo {
		downgrade = downgrade || rec.RuleID == recommend.RuleDowngradeCandidate
	}
	if !cacheRec || !downgrade {
		t.Fatalf("expected cache and compatible downgrade recommendations, got %+v %+v", aboveMin.TierOne, aboveMin.TierTwo)
	}
}

func TestEvaluateProviderComparisonDeduplicatesSnapshotsAndFiltersDeprecated(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"gpt-4o":            {Provider: "openai", InputPer1M: 3, OutputPer1M: 6, CanonicalModel: "gpt-4o"},
		"gpt-4o-2024-08-06": {Provider: "openai", InputPer1M: 4, OutputPer1M: 7, CanonicalModel: "gpt-4o"},
		"gpt-4o-2024-11-20": {Provider: "openai", InputPer1M: 4, OutputPer1M: 7, CanonicalModel: "gpt-4o"},
		"azure/gpt-4o":      {Provider: "azure", InputPer1M: 2, OutputPer1M: 4, CanonicalModel: "gpt-4o", RegionScope: "global"},
		"azure/eu.gpt-4o":   {Provider: "azure", InputPer1M: 3, OutputPer1M: 5, CanonicalModel: "gpt-4o", RegionScope: "regional"},
		"retired/gpt-4o":    {Provider: "retired", InputPer1M: 0.1, OutputPer1M: 0.2, CanonicalModel: "gpt-4o", Status: "deprecated"},
	})
	got, err := Evaluate(pack, Request{Model: "gpt-4o", Calls: 10, AvgIn: 1000, AvgOut: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ProviderComparison) != 3 {
		t.Fatalf("expected selected OpenAI plus two Azure regions, got %+v", got.ProviderComparison)
	}
	if !got.ProviderComparison[2].Selected || got.ProviderComparison[2].ModelID != "gpt-4o" {
		t.Fatalf("selected model should be retained as a baseline even when deprecated: %+v", got.ProviderComparison)
	}
	if got.ProviderComparison[2].DiffUSD == nil {
		t.Fatalf("selected model baseline should show current cost even when deprecated: %+v", got.ProviderComparison[2])
	}
	if *got.ProviderComparison[2].DiffUSD != 0 || got.ProviderComparison[2].DiffPct == nil || *got.ProviderComparison[2].DiffPct != 0 {
		t.Fatalf("selected model comparison should show zero difference: %+v", got.ProviderComparison[2])
	}
	for _, row := range got.ProviderComparison {
		if strings.Contains(row.ModelID, "2024-") || row.Provider == "retired" {
			t.Fatalf("snapshot/deprecated candidate should not be included: %+v", row)
		}
	}
	selectedFound := false
	for _, row := range got.ProviderComparison {
		selectedFound = selectedFound || row.Selected && row.ModelID == "gpt-4o"
	}
	if !selectedFound {
		t.Fatalf("selected model should win same provider/region deduplication: %+v", got.ProviderComparison)
	}
}

func TestEvaluateCacheComparisonMinimumPriceAndMinimumFlag(t *testing.T) {
	minimum := int64(1024)
	pack := testPack(map[string]intel.ModelSpec{
		"current":     {Provider: "openai", InputPer1M: 10, OutputPer1M: 20, SupportsPromptCaching: true, CachedInputPer1M: price(1), CanonicalModel: "family", MinCacheTokens: &minimum},
		"current-alt": {Provider: "openai", InputPer1M: 11, OutputPer1M: 22, SupportsPromptCaching: true, CachedInputPer1M: price(1), CanonicalModel: "family", MinCacheTokens: &minimum},
		"other/alt":   {Provider: "other", InputPer1M: 5, OutputPer1M: 10, SupportsPromptCaching: true, CachedInputPer1M: price(0.5), CanonicalModel: "family", MinCacheTokens: &minimum},
	})
	got, err := Evaluate(pack, Request{Model: "current", Calls: 2, AvgIn: 100, AvgOut: 10, CachePct: 50})
	if err != nil {
		t.Fatal(err)
	}
	var other *ProviderComparisonRow
	for i := range got.ProviderComparison {
		if got.ProviderComparison[i].Provider == "other" {
			other = &got.ProviderComparison[i]
		}
	}
	if other == nil || !other.CacheBelowMinimum || other.MonthlyUSD != 0.0012 {
		t.Fatalf("expected below-min cache flag and uncached pricing fallback, got %+v", other)
	}
}

func TestEvaluateCachingCandidateWhenSelectedLacksCaching(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"uncached": {Provider: "together", InputPer1M: 10, OutputPer1M: 20, SupportsPromptCaching: false, CanonicalModel: "shared"},
		"cached":   {Provider: "deepinfra", InputPer1M: 10, OutputPer1M: 20, SupportsPromptCaching: true, CachedInputPer1M: price(1), CanonicalModel: "shared"},
	})
	got, err := Evaluate(pack, Request{Model: "uncached", Calls: 10, AvgIn: 10000, AvgOut: 1000, CachePct: 50})
	if err != nil {
		t.Fatal(err)
	}
	var cachedRow *ProviderComparisonRow
	for i := range got.ProviderComparison {
		if got.ProviderComparison[i].Provider == "deepinfra" {
			cachedRow = &got.ProviderComparison[i]
		}
	}
	// uncached input 50k * 10 + cached input 50k * 1 + output 10k * 20 = 0.75 USD
	if cachedRow == nil || cachedRow.MonthlyUSD != 0.75 {
		t.Fatalf("expected caching candidate to apply cache_pct even when selected model lacks caching, got %+v", cachedRow)
	}
}

func TestEvaluateLargeCallsNoOverflowAndFast(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"bulk": {Provider: "bulk", InputPer1M: 1, OutputPer1M: 2},
	})
	start := time.Now()
	got, err := Evaluate(pack, Request{Model: "bulk", Calls: 100_000_000, AvgIn: 1000, AvgOut: 100, CachePct: 25})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("evaluation must be O(1) in calls, took %s", elapsed)
	}
	if got.Breakdown.TotalIn != 100_000_000_000 || got.Breakdown.TotalOut != 10_000_000_000 || got.Breakdown.TotalUSD != 120_000 {
		t.Fatalf("large workload overflowed or priced incorrectly: %+v", got.Breakdown)
	}
}

func TestEvaluateRejectsInt64Overflow(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"bulk": {Provider: "bulk", InputPer1M: 1, OutputPer1M: 2},
	})
	if _, err := Evaluate(pack, Request{Model: "bulk", Calls: math.MaxInt64, AvgIn: 2}); err == nil {
		t.Fatal("expected token total overflow to be rejected")
	}
}

func TestEvaluateVeryLargeButFiniteWorkloadDoesNotOverflowCachedAverage(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"cached": {Provider: "openai", InputPer1M: 1, OutputPer1M: 1, CachedInputPer1M: price(0.5), SupportsPromptCaching: true},
	})
	got, err := Evaluate(pack, Request{Model: "cached", Calls: 1, AvgIn: 100_000_000_000_000, AvgOut: 0, CachePct: 50})
	if err != nil {
		t.Fatal(err)
	}
	if got.Breakdown.TotalIn != 100_000_000_000_000 || got.Breakdown.CachedUSD != 25_000_000 || got.Breakdown.UncachedUSD != 50_000_000 {
		t.Fatalf("large finite token/cache estimate is incorrect: %+v", got.Breakdown)
	}
}

func TestEvaluateRejectsUnknownAndInvalidRequests(t *testing.T) {
	pack := intel.Embedded()
	for _, req := range []Request{
		{Model: "missing"},
		{Model: "gpt-4o", Calls: -1},
		{Model: "gpt-4o", CachePct: 101},
		{Model: "gpt-4o", CachePct: math.NaN()},
		{Model: "gpt-4o", ReasoningPct: -1},
		{Model: "gpt-4o", ReasoningPct: 101},
		{Model: "gpt-4o", ReasoningPct: math.NaN()},
	} {
		if _, err := Evaluate(pack, req); err == nil {
			t.Errorf("Evaluate(%+v) expected an error", req)
		}
	}
}

func TestEvaluateOmitsUnattributedScope(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"claude-3-5-sonnet-20241022": {
			Provider:              "anthropic",
			InputPer1M:            3,
			OutputPer1M:           15,
			CachedInputPer1M:      price(0.3),
			SupportsPromptCaching: true,
			SupportsBatch:         true,
			BatchDiscountPct:      price(50),
		},
	})
	got, err := Evaluate(pack, Request{
		Model:  "claude-3-5-sonnet-20241022",
		Calls:  100000,
		AvgIn:  4000,
		AvgOut: 400,
	})
	if err != nil {
		t.Fatal(err)
	}
	var hasCache bool
	for _, rec := range append(append([]recommend.Recommendation{}, got.TierOne...), got.TierTwo...) {
		if rec.RuleID == recommend.RuleBatchAPI {
			t.Fatalf("simulator must not emit batch_api for interactive default workload: %+v", rec)
		}
		if rec.RuleID == recommend.RulePromptCaching {
			hasCache = true
		}
		if strings.Contains(rec.Title, "(unattributed)") || strings.Contains(rec.Scope, "(unattributed)") {
			t.Fatalf("calculator recommendation leaked (unattributed) scope: %+v", rec)
		}
	}
	if !hasCache {
		t.Fatalf("expected caching recommendation, got tier_one=%+v tier_two=%+v", got.TierOne, got.TierTwo)
	}
}

func TestEvaluateReasoningShareAndOverthinkingEffort(t *testing.T) {
	pack := testPack(map[string]intel.ModelSpec{
		"thinker": {
			Provider:              "anthropic",
			InputPer1M:            5,
			OutputPer1M:           25,
			SupportsReasoning:     true,
			ReasoningEffortLevels: []string{"low", "medium", "high"},
		},
		"plain": {
			Provider:          "openai",
			InputPer1M:        5,
			OutputPer1M:       25,
			SupportsReasoning: false,
		},
	})
	got, err := Evaluate(pack, Request{
		Model:           "thinker",
		Calls:           50000,
		AvgIn:           4000,
		AvgOut:          800,
		ReasoningPct:    85,
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Breakdown.TotalReasoning != 34_000_000 || got.Breakdown.ReasoningOutputUSD != 850 || got.Breakdown.VisibleOutputUSD != 150 || got.Breakdown.OutputUSD != 1000 {
		t.Fatalf("unexpected reasoning cost breakdown: %+v", got.Breakdown)
	}
	var foundOverthinking bool
	for _, rec := range got.TierTwo {
		if rec.RuleID != recommend.RuleOverthinkingEffort {
			continue
		}
		foundOverthinking = true
		if strings.Contains(rec.Title, "(unattributed)") || strings.Contains(rec.Detail, "(unattributed)") {
			t.Fatalf("overthinking recommendation leaked (unattributed): %+v", rec)
		}
		if !strings.HasPrefix(rec.Detail, "This workload averages ") {
			t.Fatalf("expected cleaned detail prefix, got: %q", rec.Detail)
		}
		if !strings.Contains(rec.Detail, "high → medium") {
			t.Fatalf("expected high → medium suggestion, got: %q", rec.Detail)
		}
	}
	if !foundOverthinking {
		t.Fatalf("expected overthinking_effort recommendation in tier_two, got: %+v", got.TierTwo)
	}

	plain, err := Evaluate(pack, Request{
		Model:           "plain",
		Calls:           50000,
		AvgIn:           4000,
		AvgOut:          800,
		ReasoningPct:    85,
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Breakdown.TotalReasoning != 0 || plain.Breakdown.ReasoningOutputUSD != 0 || plain.Breakdown.VisibleOutputUSD != plain.Breakdown.OutputUSD {
		t.Fatalf("non-reasoning model must ignore reasoning_pct: %+v", plain.Breakdown)
	}
}
