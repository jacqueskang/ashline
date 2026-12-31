package recommend

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func strPtr(s string) *string { return &s }
func int64Ptr(n int64) *int64 { return &n }
func boolPtr(b bool) *bool    { return &b }

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func makeEvents(n int, agent, model string, in, out, cached int64, isStream bool, outcome string, retries int64) []event.Event {
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	outEvents := make([]event.Event, 0, n)
	for i := 0; i < n; i++ {
		ev := event.Event{
			EventID:       "e",
			TS:            ts,
			AppID:         "app",
			Provider:      "openai",
			Model:         model,
			TokensIn:      in,
			TokensOut:     out,
			TokensCached:  int64Ptr(cached),
			Agent:         strPtr(agent),
			IsStream:      boolPtr(isStream),
			OutcomeStatus: strPtr(outcome),
			RetryCount:    int64Ptr(retries),
		}
		outEvents = append(outEvents, ev)
	}
	return outEvents
}

func findRule(recs []Recommendation, ruleID, scope string) (Recommendation, bool) {
	for _, r := range recs {
		if r.RuleID == ruleID && r.Scope == scope {
			return r, true
		}
	}
	return Recommendation{}, false
}

func TestRule_LosslessUpgrade(t *testing.T) {
	pack := &intel.Pack{
		PackVersion: "test",
		Currency:    "USD",
		Models: map[string]intel.ModelSpec{
			"gpt-4o": {
				Provider:            "openai",
				Tier:                "flagship",
				InputPer1M:          2.50,
				OutputPer1M:         10.00,
				LosslessReplacement: "gpt-4.1",
			},
			"gpt-4.1": {
				Provider:    "openai",
				Tier:        "flagship",
				InputPer1M:  2.00,
				OutputPer1M: 8.00,
			},
		},
	}
	// 1 call gpt-4o: 1M in, 1M out -> $2.50 + $10.00 = $12.50
	// gpt-4.1: 1M in, 1M out -> $2.00 + $8.00 = $10.00 -> save $2.50 (20.0%)
	events := makeEvents(1, "chat", "gpt-4o", 1_000_000, 1_000_000, 0, true, "success", 0)
	recs := Generate(events, pack)

	r, ok := findRule(recs, RuleLosslessUpgrade, "chat / gpt-4o")
	if !ok {
		t.Fatalf("expected lossless_upgrade recommendation, got %+v", recs)
	}
	if r.Tier != 1 || r.EstSavingsUSD == nil || r.EstSavingsPct == nil {
		t.Fatalf("unexpected lossless_upgrade fields: %+v", r)
	}
	if !almostEqual(*r.EstSavingsUSD, 2.50) || !almostEqual(*r.EstSavingsPct, 20.0) {
		t.Fatalf("expected ($2.50, 20%%), got ($%f, %f%%)", *r.EstSavingsUSD, *r.EstSavingsPct)
	}

	// Dated snapshot gpt-4o-2024-08-06 normalizes to gpt-4o and triggers Tier 1 upgrade to gpt-4.1.
	dated := makeEvents(1, "chat", "gpt-4o-2024-08-06", 1_000_000, 1_000_000, 0, true, "success", 0)
	datedRecs := Generate(dated, pack)
	dr, ok := findRule(datedRecs, RuleLosslessUpgrade, "chat / gpt-4o-2024-08-06")
	if !ok {
		t.Fatalf("expected lossless_upgrade recommendation for gpt-4o-2024-08-06, got %+v", datedRecs)
	}
	if dr.Tier != 1 || dr.EstSavingsUSD == nil || !almostEqual(*dr.EstSavingsUSD, 2.50) {
		t.Fatalf("unexpected lossless_upgrade for dated gpt-4o: %+v", dr)
	}
	if !strings.Contains(dr.Title, "gpt-4o-2024-08-06 → gpt-4.1") {
		t.Fatalf("expected original model ID preserved in title, got %q", dr.Title)
	}

	// Self-replacement guard: if canonicalID == lossless_replacement, never recommend self.
	selfPack := &intel.Pack{
		PackVersion: "test",
		Currency:    "USD",
		Models: map[string]intel.ModelSpec{
			"gpt-4.1": {
				Provider:            "openai",
				Tier:                "flagship",
				InputPer1M:          2.0,
				OutputPer1M:         8.0,
				LosslessReplacement: "gpt-4.1",
			},
		},
	}
	selfEvents := makeEvents(1, "chat", "gpt-4.1-2025-04-14", 1_000_000, 1_000_000, 0, true, "success", 0)
	if _, ok := findRule(Generate(selfEvents, selfPack), RuleLosslessUpgrade, "chat / gpt-4.1-2025-04-14"); ok {
		t.Fatalf("self-replacement should never trigger lossless_upgrade")
	}

	// Same-price replacement with fewer than downgradeMinCalls calls should NOT trigger.
	samePricePack := &intel.Pack{
		PackVersion: "test",
		Currency:    "USD",
		Models: map[string]intel.ModelSpec{
			"old-model": {
				Provider:            "anthropic",
				Tier:                "mid",
				InputPer1M:          3.0,
				OutputPer1M:         15.0,
				LosslessReplacement: "new-model",
			},
			"new-model": {
				Provider:    "anthropic",
				Tier:        "mid",
				InputPer1M:  3.0,
				OutputPer1M: 15.0,
			},
		},
	}
	samePrice := makeEvents(1, "docs", "old-model", 100_000, 100_000, 0, false, "success", 0)
	if _, ok := findRule(Generate(samePrice, samePricePack), RuleLosslessUpgrade, "docs / old-model"); ok {
		t.Fatalf("same-price replacement below call threshold should not trigger lossless_upgrade")
	}
}

func TestRule_PromptCaching(t *testing.T) {
	pack := intel.Embedded()
	// Trigger: 10 calls, avg in 2000 (>=1000), hit rate 10% (<20%) on gpt-4.1 ($2.00 in, $0.50 cached, $8.00 out)
	events := makeEvents(10, "rag", "gpt-4.1", 2000, 100, 200, true, "success", 0)
	recs := Generate(events, pack)

	r, ok := findRule(recs, RulePromptCaching, "rag / gpt-4.1")
	if !ok {
		t.Fatalf("expected prompt_caching recommendation, got %+v", recs)
	}
	// totalIn=20,000; targetCached=10,000; currentCached=2,000; shift=8,000
	// savings = 8,000 * (2.00 - 0.50) / 1M = 0.012
	if r.Tier != 1 || r.EstSavingsUSD == nil || !almostEqual(*r.EstSavingsUSD, 0.012) {
		t.Fatalf("unexpected caching savings: %+v", r)
	}
	if !strings.Contains(r.Detail, "50%") {
		t.Fatalf("expected detail to state 50%% conservative assumption: %s", r.Detail)
	}

	// Boundary checks: calls < 10, avgIn < 1000, hit rate >= 20%
	for _, tc := range []struct {
		name   string
		events []event.Event
	}{
		{"too few calls", makeEvents(9, "rag", "gpt-4.1", 2000, 100, 0, true, "success", 0)},
		{"avg in too small", makeEvents(10, "rag", "gpt-4.1", 999, 100, 0, true, "success", 0)},
		{"hit rate already >=20%", makeEvents(10, "rag", "gpt-4.1", 2000, 100, 400, true, "success", 0)},
	} {
		if _, ok := findRule(Generate(tc.events, pack), RulePromptCaching, "rag / gpt-4.1"); ok {
			t.Errorf("%s: did not expect prompt_caching trigger", tc.name)
		}
	}
}

func TestRule_ExcessiveRetries(t *testing.T) {
	pack := intel.Embedded()

	retries := makeEvents(10, "sync", "gpt-4.1-mini", 100, 50, 0, false, "success", 0)
	for i := 0; i < 5; i++ {
		retries[i].RetryCount = int64Ptr(1)
	}
	r, ok := findRule(Generate(retries, pack), RuleExcessiveRetries, "sync / gpt-4.1-mini")
	if !ok || r.Tier != 1 || !strings.Contains(r.Detail, "5 retries (50.0% retries per call)") {
		t.Fatalf("expected excessive retries at the 5/10 boundary, got %+v", r)
	}
	if r.EstSavingsUSD != nil || r.EstSavingsPct != nil {
		t.Fatalf("retry-only data must not fabricate an estimated saving: %+v", r)
	}

	tooFewCalls := makeEvents(9, "sync", "gpt-4.1-mini", 100, 50, 0, false, "success", 1)
	if got := Generate(tooFewCalls, pack); hasRule(got, RuleExcessiveRetries) {
		t.Fatalf("fewer than 10 calls must not trigger excessive_retries: %+v", got)
	}

	tooFewRetries := makeEvents(10, "quiet-retries", "gpt-4.1-mini", 100, 50, 0, false, "success", 0)
	for i := 0; i < 4; i++ {
		tooFewRetries[i].RetryCount = int64Ptr(1)
	}
	if got := Generate(tooFewRetries, pack); hasRule(got, RuleExcessiveRetries) {
		t.Fatalf("fewer than 5 retries must not trigger excessive_retries: %+v", got)
	}

	lowRate := makeEvents(100, "quiet-errors", "gpt-4.1-mini", 100, 50, 0, false, "success", 0)
	for i := 0; i < 4; i++ {
		lowRate[i].OutcomeStatus = strPtr("error")
	}
	if got := Generate(lowRate, pack); hasRule(got, RuleExcessiveRetries) {
		t.Fatalf("4%% error rate should not trigger excessive_retries: %+v", got)
	}
}

func TestRule_ExcessiveRetriesErrorCostAndMissingTokens(t *testing.T) {
	pack := intel.Embedded()
	errors := makeEvents(100, "gateway", "gpt-4.1", 0, 0, 0, false, "success", 0)
	for i := 0; i < 5; i++ {
		errors[i].TokensIn = 1_000_000
		errors[i].TokensOut = 100_000
		if i < 3 {
			status := 429
			errors[i].StatusCode = &status
		} else {
			errors[i].OutcomeStatus = strPtr("timeout")
		}
	}
	r, ok := findRule(Generate(errors, pack), RuleExcessiveRetries, "gateway / gpt-4.1")
	if !ok {
		t.Fatal("5/100 429 and timeout calls should trigger excessive_retries")
	}
	if !strings.Contains(r.Detail, "5 failed calls (5.0%)") || !strings.Contains(r.Detail, "token-priced failed calls (5) cost an estimated $14.00") {
		t.Fatalf("expected exact observable error-call cost, got %s", r.Detail)
	}
	if r.EstSavingsUSD != nil {
		t.Fatalf("error call cost is not guaranteed savings; do not populate est_savings_usd: %+v", r)
	}

	noTokens := makeEvents(10, "no-token-errors", "gpt-4.1", 0, 0, 0, false, "success", 0)
	for i := 0; i < 5; i++ {
		noTokens[i].OutcomeStatus = strPtr("error")
	}
	r, ok = findRule(Generate(noTokens, pack), RuleExcessiveRetries, "no-token-errors / gpt-4.1")
	if !ok || !strings.Contains(r.Detail, "failed calls had no priced token counts") || strings.Contains(r.Detail, "$0.00") {
		t.Fatalf("missing token usage must not fabricate a cost: %+v", r)
	}
}

func TestRule_BatchAPI(t *testing.T) {
	pack := intel.Embedded()

	// 50 calls, 45 non-stream (90%), 5 stream, gpt-4.1: cost >= $0.10
	events := append(
		makeEvents(45, "summary", "gpt-4.1", 1000, 200, 0, false, "success", 0),
		makeEvents(5, "summary", "gpt-4.1", 1000, 200, 0, true, "success", 0)...,
	)
	// Cost per call = 1000*2/1M + 200*8/1M = 0.0036; 50 calls = $0.18; 50% discount = $0.09
	recs := Generate(events, pack)
	r, ok := findRule(recs, RuleBatchAPI, "summary / gpt-4.1")
	if !ok {
		t.Fatalf("expected batch_api recommendation, got %+v", recs)
	}
	if r.Tier != 1 || r.EstSavingsUSD == nil || !almostEqual(*r.EstSavingsUSD, 0.09) || !almostEqual(*r.EstSavingsPct, 50.0) {
		t.Fatalf("unexpected batch_api savings: %+v", r)
	}

	// Boundary checks.
	if _, ok := findRule(Generate(makeEvents(49, "summary", "gpt-4.1", 2000, 500, 0, false, "success", 0), pack), RuleBatchAPI, "summary / gpt-4.1"); ok {
		t.Errorf("49 calls should not trigger batch_api")
	}
	tooLowCost := makeEvents(50, "cheap", "gpt-4.1-nano", 100, 50, 0, false, "success", 0)
	if _, ok := findRule(Generate(tooLowCost, pack), RuleBatchAPI, "cheap / gpt-4.1-nano"); ok {
		t.Errorf("spend < $0.10 should not trigger batch_api")
	}
	halfStream := append(
		makeEvents(25, "live", "gpt-4.1", 2000, 500, 0, false, "success", 0),
		makeEvents(25, "live", "gpt-4.1", 2000, 500, 0, true, "success", 0)...,
	)
	if _, ok := findRule(Generate(halfStream, pack), RuleBatchAPI, "live / gpt-4.1"); ok {
		t.Errorf("50%% streaming should suppress batch_api")
	}
	underHalfStream := append(
		makeEvents(26, "live", "gpt-4.1", 2000, 500, 0, false, "success", 0),
		makeEvents(24, "live", "gpt-4.1", 2000, 500, 0, true, "success", 0)...,
	)
	if r, ok := findRule(Generate(underHalfStream, pack), RuleBatchAPI, "live / gpt-4.1"); !ok || !strings.Contains(r.Detail, "48% streaming") {
		t.Errorf("less than 50%% streaming should remain eligible for batch_api, got %+v", r)
	}
}

func TestRule_CacheWriteOverhead(t *testing.T) {
	cacheRead := 1.0
	cacheWrite := 20.0
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"cached-model": {
			Provider: "openai", InputPer1M: 10, OutputPer1M: 20,
			CachedInputPer1M: &cacheRead, CacheWritePer1M: &cacheWrite,
			SupportsPromptCaching: true,
		},
	}}
	events := makeEvents(10, "cache-heavy", "cached-model", 1_000_000, 0, 100_000, false, "success", 0)
	for i := range events {
		events[i].TokensCacheWrite = int64Ptr(200_000)
	}
	recs := Generate(events, pack)
	r, ok := findRule(recs, RuleCacheWriteOverhead, "cache-heavy / cached-model")
	if !ok {
		t.Fatalf("expected cache_write_overhead recommendation, got %+v", recs)
	}
	// Per call: $2.00 write premium - $0.90 cache-read savings; 10 calls = $11.
	if r.Tier != 1 || r.EstSavingsUSD == nil || !almostEqual(*r.EstSavingsUSD, 11) {
		t.Fatalf("unexpected net cache overhead: %+v", r)
	}
	if !strings.Contains(r.Detail, "$20.00 in premiums") || !strings.Contains(r.Detail, "$9.00") {
		t.Fatalf("detail should quantify write premium and read savings: %s", r.Detail)
	}

	profitable := makeEvents(10, "cache-profitable", "cached-model", 1_000_000, 0, 500_000, false, "success", 0)
	for i := range profitable {
		profitable[i].TokensCacheWrite = int64Ptr(200_000)
	}
	if got := Generate(profitable, pack); hasRule(got, RuleCacheWriteOverhead) {
		t.Fatalf("net-positive cache workload must not trigger overhead: %+v", got)
	}

	noWrites := makeEvents(10, "no-cache-writes", "cached-model", 1_000_000, 0, 100_000, false, "success", 0)
	if got := Generate(noWrites, pack); hasRule(got, RuleCacheWriteOverhead) {
		t.Fatalf("cache_write_overhead requires cache writes: %+v", got)
	}

	tooFew := events[:9]
	if got := Generate(tooFew, pack); hasRule(got, RuleCacheWriteOverhead) {
		t.Fatalf("fewer than 10 calls must not trigger cache_write_overhead: %+v", got)
	}
}

func TestRule_BatchAPISupportedAPIFilter(t *testing.T) {
	discount := 50.0
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"no-batch": {
			Provider: "openai", InputPer1M: 10, OutputPer1M: 20,
			SupportsBatch: true, BatchDiscountPct: &discount,
			SupportedAPIs: []string{"chat.completions", "responses"},
		},
		"with-batch": {
			Provider: "openai", InputPer1M: 10, OutputPer1M: 20,
			SupportsBatch: true, BatchDiscountPct: &discount,
			SupportedAPIs: []string{"chat.completions", "batch"},
		},
		"unspecified-apis": {
			Provider: "openai", InputPer1M: 10, OutputPer1M: 20,
			SupportsBatch: true, BatchDiscountPct: &discount,
		},
	}}

	withoutBatch := makeEvents(50, "batch-filter", "no-batch", 1000, 200, 0, false, "success", 0)
	if got := Generate(withoutBatch, pack); hasRule(got, RuleBatchAPI) {
		t.Fatalf("non-empty supported_apis without batch must suppress the recommendation: %+v", got)
	}

	withBatch := makeEvents(50, "batch-allowed", "with-batch", 1000, 200, 0, false, "success", 0)
	if got := Generate(withBatch, pack); !hasRule(got, RuleBatchAPI) {
		t.Fatalf("supported_apis containing batch should allow the recommendation: %+v", got)
	}

	unspecified := makeEvents(50, "batch-unspecified", "unspecified-apis", 1000, 200, 0, false, "success", 0)
	if got := Generate(unspecified, pack); !hasRule(got, RuleBatchAPI) {
		t.Fatalf("empty supported_apis should retain the supports_batch fallback: %+v", got)
	}
}

func TestRule_DowngradeCandidate(t *testing.T) {
	pack := &intel.Pack{
		PackVersion: "test",
		Currency:    "USD",
		Models: map[string]intel.ModelSpec{
			"gpt-4o": {
				Provider:            "openai",
				Tier:                "flagship",
				InputPer1M:          2.5,
				OutputPer1M:         10.0,
				DowngradeCandidates: []string{"gpt-4.1-mini", "gpt-4o-mini"},
			},
			"gpt-4.1": {
				Provider:            "openai",
				Tier:                "flagship",
				InputPer1M:          2.0,
				OutputPer1M:         8.0,
				DowngradeCandidates: []string{"gpt-4.1-mini"},
			},
			"gpt-4.1-mini": {
				Provider:    "openai",
				Tier:        "mini",
				InputPer1M:  0.4,
				OutputPer1M: 1.6,
			},
			"gpt-4o-mini": {
				Provider:    "openai",
				Tier:        "mini",
				InputPer1M:  0.15,
				OutputPer1M: 0.60,
			},
		},
	}

	// 10 calls gpt-4o, avg out 200 (<=300): candidates gpt-4.1-mini & gpt-4o-mini (cheaper!)
	events := makeEvents(10, "classify", "gpt-4o", 2000, 200, 0, true, "success", 0)
	recs := Generate(events, pack)

	r, ok := findRule(recs, RuleDowngradeCandidate, "classify / gpt-4o")
	if !ok {
		t.Fatalf("expected downgrade_candidate recommendation, got %+v", recs)
	}
	if r.Tier != 2 {
		t.Fatalf("expected Tier 2, got %d", r.Tier)
	}
	if !strings.Contains(r.Title, "gpt-4o-mini") || !strings.Contains(strings.ToLower(r.Title), "verify quality") {
		t.Fatalf("expected cheapest candidate gpt-4o-mini with quality verification notice, got %q", r.Title)
	}
	// gpt-4o: 20k*2.5 + 2k*10 = 0.05 + 0.02 = 0.07
	// gpt-4o-mini: 20k*0.15 + 2k*0.60 = 0.003 + 0.0012 = 0.0042 -> save 0.0658 (94%)
	if r.EstSavingsUSD == nil || !almostEqual(*r.EstSavingsUSD, 0.0658) || !almostEqual(*r.EstSavingsPct, 94.0) {
		t.Fatalf("unexpected downgrade savings: %+v", r)
	}

	// Boundary checks: avgOut > 300, calls < 10, mini model.
	if _, ok := findRule(Generate(makeEvents(10, "essay", "gpt-4.1", 2000, 301, 0, true, "success", 0), pack), RuleDowngradeCandidate, "essay / gpt-4.1"); ok {
		t.Errorf("avgOut=301 should not trigger downgrade_candidate")
	}
	if _, ok := findRule(Generate(makeEvents(9, "classify", "gpt-4.1", 2000, 100, 0, true, "success", 0), pack), RuleDowngradeCandidate, "classify / gpt-4.1"); ok {
		t.Errorf("calls=9 should not trigger downgrade_candidate")
	}
	if _, ok := findRule(Generate(makeEvents(20, "small", "gpt-4.1-mini", 2000, 100, 0, true, "success", 0), pack), RuleDowngradeCandidate, "small / gpt-4.1-mini"); ok {
		t.Errorf("mini tier should not trigger downgrade_candidate")
	}
}

func TestRule_DowngradeCandidate_OneTierStepAndReasoningVisibleOut(t *testing.T) {
	pack := &intel.Pack{
		PackVersion: "test",
		Currency:    "USD",
		Models: map[string]intel.ModelSpec{
			"claude-opus-5-6": {
				Provider:            "anthropic",
				Tier:                "flagship",
				InputPer1M:          4.0,
				OutputPer1M:         20.0,
				DowngradeCandidates: []string{"claude-sonnet-5-6"},
			},
			"claude-sonnet-5-6": {
				Provider:            "anthropic",
				Tier:                "mid",
				InputPer1M:          2.0,
				OutputPer1M:         10.0,
				DowngradeCandidates: []string{"claude-haiku-5-5"},
			},
			"claude-haiku-5-5": {
				Provider:    "anthropic",
				Tier:        "nano",
				InputPer1M:  0.1,
				OutputPer1M: 0.5,
			},
		},
	}

	ts := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	makeReasoningEvents := func(calls int, agent, model string, tokensOut, tokensReasoning int64) []event.Event {
		out := make([]event.Event, 0, calls)
		for i := 0; i < calls; i++ {
			f := agent
			tr := tokensReasoning
			out = append(out, event.Event{
				EventID:         "e",
				TS:              ts,
				Provider:        "anthropic",
				Model:           model,
				TokensIn:        4000,
				TokensOut:       tokensOut,
				TokensReasoning: &tr,
				Agent:           &f,
				OutcomeStatus:   strPtr("success"),
			})
		}
		return out
	}

	// 1. flagship -> mid step-down (not jumping to nano) with reasoning tokens.
	recs1 := Generate(makeReasoningEvents(50, "analysis", "claude-opus-5-6", 800, 600), pack)
	r1, ok := findRule(recs1, RuleDowngradeCandidate, "analysis / claude-opus-5-6")
	if !ok {
		t.Fatalf("expected ASH201 for claude-opus-5-6, got %+v", recs1)
	}
	if !strings.Contains(r1.Title, "claude-sonnet-5-6") {
		t.Fatalf("expected single-tier downgrade to claude-sonnet-5-6, got %q", r1.Title)
	}
	if r1.EstSavingsPct == nil || !almostEqual(*r1.EstSavingsPct, 50.0) {
		t.Fatalf("expected 50%% savings for opus->sonnet, got %+v", r1.EstSavingsPct)
	}

	// 2. flagship -> mid still triggers on long non-reasoning output (1500 tokens).
	recs2 := Generate(makeReasoningEvents(50, "longform", "claude-opus-5-6", 1500, 0), pack)
	r2, ok := findRule(recs2, RuleDowngradeCandidate, "longform / claude-opus-5-6")
	if !ok || !strings.Contains(r2.Title, "claude-sonnet-5-6") {
		t.Fatalf("expected opus->sonnet even at out=1500, got %+v", recs2)
	}

	// 3. mid -> nano respects visible output <= 300.
	recs3Long := Generate(makeReasoningEvents(50, "draft", "claude-sonnet-5-6", 800, 0), pack)
	if _, ok := findRule(recs3Long, RuleDowngradeCandidate, "draft / claude-sonnet-5-6"); ok {
		t.Fatalf("expected no sonnet->haiku downgrade at visibleAvgOut=800, got %+v", recs3Long)
	}
	recs3ShortVis := Generate(makeReasoningEvents(50, "route", "claude-sonnet-5-6", 800, 600), pack)
	r3, ok := findRule(recs3ShortVis, RuleDowngradeCandidate, "route / claude-sonnet-5-6")
	if !ok || !strings.Contains(r3.Title, "claude-haiku-5-5") {
		t.Fatalf("expected sonnet->haiku downgrade at visibleAvgOut=200 (800-600), got %+v", recs3ShortVis)
	}
}

func TestDeterministicSortOrder(t *testing.T) {
	pack := intel.Embedded()
	var events []event.Event
	// Generates Tier 1 lossless_upgrade (big), Tier 1 prompt_caching (small), Tier 1 excessive_retries (no estimated savings), Tier 2 downgrade_candidate.
	events = append(events, makeEvents(10, "f1", "gpt-4o", 5000, 200, 0, true, "error", 0)...)
	events = append(events, makeEvents(10, "f2", "gpt-4.1", 2000, 100, 0, true, "success", 0)...)

	recs := Generate(events, pack)
	if len(recs) < 4 {
		t.Fatalf("expected at least 4 recommendations, got %d: %+v", len(recs), recs)
	}

	for i := 1; i < len(recs); i++ {
		prev, curr := recs[i-1], recs[i]
		if prev.Tier > curr.Tier {
			t.Fatalf("tier out of order at %d: %+v before %+v", i, prev, curr)
		}
		if prev.Tier == curr.Tier {
			pHas, cHas := prev.EstSavingsUSD != nil, curr.EstSavingsUSD != nil
			if !pHas && cHas {
				t.Fatalf("nil savings sorted before non-nil at %d: %+v before %+v", i, prev, curr)
			}
			if pHas && cHas && *prev.EstSavingsUSD < *curr.EstSavingsUSD {
				t.Fatalf("savings not descending at %d: %+v before %+v", i, prev, curr)
			}
		}
	}
	for _, rec := range recs {
		if want := RuleCode(rec.RuleID); rec.RuleCode == "" || rec.RuleCode != want {
			t.Errorf("recommendation rule code = %q for %q, want %q", rec.RuleCode, rec.RuleID, want)
		}
	}
	for _, ignore := range []string{CodeLosslessUpgrade, RuleLosslessUpgrade} {
		acc := NewAccumulatorWithOptions(pack, Options{IgnoreRules: []string{ignore}})
		for _, ev := range events {
			acc.Add(ev)
		}
		for _, rec := range acc.Build() {
			if rec.RuleID == RuleLosslessUpgrade {
				t.Errorf("IgnoreRules(%q) did not filter lossless_upgrade", ignore)
			}
		}
	}
	// Verify Tier 2 is strictly after Tier 1.
	if recs[len(recs)-1].Tier != 2 {
		t.Fatalf("expected last recommendation to be Tier 2, got %+v", recs[len(recs)-1])
	}
}

func TestSumCost_IncludesCacheWrite(t *testing.T) {
	pack := intel.Embedded()
	spec, ok := pack.Lookup("claude-sonnet-4-5")
	if !ok {
		t.Fatalf("missing claude-sonnet-4-5")
	}
	ev := event.Event{
		EventID:          "cw-rec-1",
		TS:               time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC),
		AppID:            "docs",
		Provider:         "anthropic",
		Model:            "claude-sonnet-4-5",
		TokensIn:         1_000_000,
		TokensOut:        100_000,
		TokensCached:     int64Ptr(400_000),
		TokensCacheWrite: int64Ptr(200_000),
	}
	// 0.4*3.00 + 0.4*0.30 + 0.2*3.75 + 0.1*15.00 = 1.20 + 0.12 + 0.75 + 1.50 = 3.57
	acc := NewAccumulator(pack)
	acc.Add(ev)
	g := acc.groups[groupKey{provider: ev.Provider, model: ev.Model}]
	got := groupCost(g, spec)
	if !almostEqual(got, 3.57) {
		t.Fatalf("expected groupCost 3.57, got %.12f", got)
	}
}

func TestUS2_LongContextTierCliffUsesPerRequestBoundaries(t *testing.T) {
	threshold := int64(1_000_000)
	longInput, longOutput := 3.0, 5.0
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"long-model": {
			Provider: "openai", InputPer1M: 1, OutputPer1M: 2,
			LongContextThresholdTokens: &threshold,
			LongContextInputPer1M:      &longInput, LongContextOutputPer1M: &longOutput,
		},
	}}

	var events []event.Event
	for i := 0; i < 5; i++ {
		events = append(events, event.Event{Provider: "openai", Model: "long-model", TokensIn: threshold + 1})
	}
	recs := Generate(events, pack)
	r, ok := findRule(recs, RuleLongContextTierCliff, "long-model")
	if !ok {
		t.Fatalf("expected long-context tier cliff, got %+v", recs)
	}
	if r.Tier != 1 || r.EstSavingsUSD == nil || !almostEqual(*r.EstSavingsUSD, 10.00001) {
		t.Fatalf("unexpected tier cliff estimate: %+v", r)
	}
	if !strings.Contains(r.Detail, "100.0% (5/5)") || !strings.Contains(r.Detail, "1000000-token threshold") {
		t.Fatalf("tier cliff should include crossing ratio and threshold: %s", r.Detail)
	}

	lowLongInput := 1.1
	pack.Models["low-cliff"] = intel.ModelSpec{
		Provider: "openai", InputPer1M: 1, OutputPer1M: 2,
		LongContextThresholdTokens: &threshold,
		LongContextInputPer1M:      &lowLongInput, LongContextOutputPer1M: &longOutput,
	}
	for _, tc := range []struct {
		name  string
		model string
		in    int64
	}{
		{name: "below threshold", model: "long-model", in: threshold - 1},
		{name: "at threshold", model: "long-model", in: threshold},
		{name: "premium below dollar threshold", model: "low-cliff", in: threshold + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caseEvents := make([]event.Event, 5)
			for i := range caseEvents {
				caseEvents[i] = event.Event{Provider: "openai", Model: tc.model, TokensIn: tc.in}
			}
			if got := Generate(caseEvents, pack); hasRule(got, RuleLongContextTierCliff) {
				t.Fatalf("case must not trigger tier cliff: %+v", got)
			}
		})
	}

	// Aggregate pricing must preserve whether each individual call crossed the
	// threshold; summing short calls must not push them into the higher tier.
	smallThreshold := int64(500)
	pack.Models["mixed"] = intel.ModelSpec{
		Provider: "openai", InputPer1M: 1, OutputPer1M: 2,
		LongContextThresholdTokens: &smallThreshold,
		LongContextInputPer1M:      &longInput, LongContextOutputPer1M: &longOutput,
	}
	mixed := NewAccumulator(pack)
	mixed.Add(event.Event{Provider: "openai", Model: "mixed", TokensIn: 100})
	mixed.Add(event.Event{Provider: "openai", Model: "mixed", TokensIn: 1000})
	g := mixed.groups[groupKey{provider: "openai", model: "mixed"}]
	if got, want := groupCost(g, pack.Models["mixed"]), 0.0031; !almostEqual(got, want) {
		t.Fatalf("mixed request group cost = %.12f, want %.12f", got, want)
	}

	aggregate := NewAccumulator(pack)
	aggregate.AddAggregate(event.Event{Provider: "openai", Model: "mixed", TokensIn: 100}, 1)
	aggregate.AddAggregate(event.Event{Provider: "openai", Model: "mixed", TokensIn: 1000}, 1)
	repeated := NewAccumulator(pack)
	repeated.Add(event.Event{Provider: "openai", Model: "mixed", TokensIn: 100})
	repeated.Add(event.Event{Provider: "openai", Model: "mixed", TokensIn: 1000})
	if got, want := aggregate.Build(), repeated.Build(); !reflect.DeepEqual(got, want) {
		t.Fatalf("aggregate tier stats = %#v, repeated = %#v", got, want)
	}
}

func hasRule(recs []Recommendation, ruleID string) bool {
	for _, rec := range recs {
		if rec.RuleID == ruleID {
			return true
		}
	}
	return false
}

func TestAccumulatorAddAggregateMatchesRepeatedAdd(t *testing.T) {
	stream := true
	reasoning := int64(3)
	effort := "high"
	tools := true
	structured := true
	ev := event.Event{
		Provider: "openai", Model: "gpt-4.1", TokensIn: 2000, TokensOut: 100,
		TokensCached: int64Ptr(500), TokensCacheWrite: int64Ptr(200),
		TokensReasoning: &reasoning, ReasoningEffort: &effort,
		UsesTools: &tools, UsesStructuredOutput: &structured, IsStream: &stream,
		OutcomeStatus: strPtr("timeout"),
	}
	aggregate := NewAccumulator(intel.Embedded())
	aggregate.AddAggregate(ev, 100)
	aggregateGroup := aggregate.groups[groupKey{provider: ev.Provider, model: ev.Model}]
	if aggregateGroup.streamCalls != 100 {
		t.Fatalf("AddAggregate streamCalls = %d, want 100", aggregateGroup.streamCalls)
	}
	if aggregateGroup.errorCalls != 100 || aggregateGroup.pricedErrorCalls != 100 {
		t.Fatalf("AddAggregate error counts = (%d total, %d priced), want (100, 100)", aggregateGroup.errorCalls, aggregateGroup.pricedErrorCalls)
	}
	repeated := NewAccumulator(intel.Embedded())
	for range 100 {
		repeated.Add(ev)
	}
	if got, want := aggregate.Build(), repeated.Build(); !reflect.DeepEqual(got, want) {
		t.Fatalf("AddAggregate Build() = %#v, repeated Add() = %#v", got, want)
	}
}

func TestUS4_OverthinkingEffortThresholdsAndFallback(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"reasoner": {
			Provider: "openai", Tier: "reasoning", InputPer1M: 2, OutputPer1M: 8,
			SupportsReasoning: true, ReasoningEffortLevels: []string{"low", "medium", "high"},
		},
	}}

	build := func(n int, reasoning, output int64, effort string) []event.Event {
		events := makeEvents(n, "intent-router", "reasoner", 100, output, 0, false, "success", 0)
		for i := range events {
			events[i].Provider = "openai"
			events[i].TokensReasoning = int64Ptr(reasoning)
			events[i].ReasoningEffort = strPtr(effort)
		}
		return events
	}

	positive := Generate(build(10, 100, 120, "high"), pack)
	r, ok := findRule(positive, RuleOverthinkingEffort, "intent-router / reasoner")
	if !ok || r.Tier != 2 || !strings.Contains(r.Detail, "high → medium") || !strings.Contains(r.Detail, "Verify accuracy") {
		t.Fatalf("expected cautious overthinking recommendation with lower effort hint, got %+v", positive)
	}

	for _, tc := range []struct {
		name   string
		events []event.Event
	}{
		{"low reasoning share", build(10, 20, 200, "high")},
		{"long visible output", build(10, 100, 400, "high")},
		{"too few calls", build(9, 200, 100, "high")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := findRule(Generate(tc.events, pack), RuleOverthinkingEffort, "intent-router / reasoner"); ok {
				t.Fatal("did not expect overthinking_effort")
			}
		})
	}

	noReasoning := build(20, 0, 40, "")
	for i := range noReasoning {
		noReasoning[i].TokensReasoning = nil
		noReasoning[i].ReasoningEffort = nil
	}
	if _, ok := findRule(Generate(noReasoning, pack), RuleOverthinkingEffort, "intent-router / reasoner"); ok {
		t.Fatal("must not infer reasoning share without tokens_reasoning")
	}

	// Mixed group: 10 events report reasoning tokens, 10 do not. The denominator
	// must only include events that reported tokens_reasoning.
	mixed := makeEvents(20, "intent-router", "reasoner", 100, 1000, 0, false, "success", 0)
	for i := 0; i < 10; i++ {
		mixed[i].TokensOut = 100
		mixed[i].TokensReasoning = int64Ptr(90)
		mixed[i].ReasoningEffort = strPtr("high")
	}
	if _, ok := findRule(Generate(mixed, pack), RuleOverthinkingEffort, "intent-router / reasoner"); !ok {
		t.Fatal("expected overthinking_effort when reasoning-reporting subset has 90% overhead and short visible output")
	}
}

func TestUS4_CachingThresholdAndCandidateHardFilters(t *testing.T) {
	cacheThreshold := int64(2048)
	contextLimit := int64(128)
	basePack := func(candidate intel.ModelSpec) *intel.Pack {
		return &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
			"source": {
				Provider: "openai", Tier: "flagship", InputPer1M: 10, OutputPer1M: 30,
				SupportsPromptCaching: true, CachedInputPer1M: floatPtr(1),
				MinCacheTokens: &cacheThreshold, DowngradeCandidates: []string{"target"},
				LosslessReplacement: "target",
			},
			"target": candidate,
		}}
	}
	target := intel.ModelSpec{Provider: "openai", Tier: "mini", InputPer1M: 1, OutputPer1M: 2}
	short := makeEvents(10, "task", "source", 1500, 20, 0, false, "success", 0)
	if _, ok := findRule(Generate(short, basePack(target)), RulePromptCaching, "task / source"); ok {
		t.Fatal("short prompt below min_cache_tokens must not suggest caching")
	}

	cases := []struct {
		name              string
		input             int64
		tools, structured bool
		candidate         intel.ModelSpec
		want              bool
	}{
		{"context too small", 200, false, false, intel.ModelSpec{Provider: "openai", Tier: "mini", InputPer1M: 1, OutputPer1M: 2, MaxContextTokens: &contextLimit}, false},
		{"tools unsupported", 100, true, false, target, false},
		{"structured output unsupported", 100, false, true, target, false},
		{"compatible candidate", 100, false, false, target, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events := makeEvents(10, "task", "source", tc.input, 20, 0, false, "success", 0)
			for i := range events {
				if tc.tools {
					events[i].UsesTools = boolPtr(true)
				}
				if tc.structured {
					events[i].UsesStructuredOutput = boolPtr(true)
				}
			}
			_, ok := findRule(Generate(events, basePack(tc.candidate)), RuleDowngradeCandidate, "task / source")
			if ok != tc.want {
				t.Fatalf("recommendation present=%v, want %v", ok, tc.want)
			}
		})
	}
}

func TestUS4_LosslessUpgradeRejectsIncompatibleCandidate(t *testing.T) {
	contextLimit := int64(128)
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"source": {Provider: "openai", Tier: "mid", InputPer1M: 10, OutputPer1M: 20, LosslessReplacement: "target"},
		"target": {Provider: "openai", Tier: "mid", InputPer1M: 1, OutputPer1M: 2, MaxContextTokens: &contextLimit},
	}}
	events := makeEvents(1, "task", "source", 129, 10, 0, false, "success", 0)
	if _, ok := findRule(Generate(events, pack), RuleLosslessUpgrade, "task / source"); ok {
		t.Fatal("lossless upgrade must exclude a candidate below observed max input")
	}
}

func TestUS4_DeprecatedModelTierOne(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"old-model": {Provider: "openai", Tier: "mid", InputPer1M: 1, OutputPer1M: 2, Status: "deprecated", DeprecatedDate: "2026-01-01"},
		"new-model": {Provider: "openai", Tier: "mid", InputPer1M: 1, OutputPer1M: 2},
	}}
	recs := Generate(makeEvents(20, "task", "old-model", 100, 20, 0, false, "success", 0), pack)
	r, ok := findRule(recs, RuleDeprecatedModel, "task / old-model")
	if !ok || r.Tier != 1 || !strings.Contains(r.Detail, "supported replacement model") || !strings.Contains(r.Detail, "2026-01-01") {
		t.Fatalf("expected Tier 1 deprecation reminder, got %+v", recs)
	}
}

func TestUS4_DeprecatedWithReplacementUsesUpgradeRule(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"old-model": {Provider: "openai", Tier: "mid", InputPer1M: 10, OutputPer1M: 20, Status: "deprecated", LosslessReplacement: "new-model"},
		"new-model": {Provider: "openai", Tier: "mid", InputPer1M: 1, OutputPer1M: 2},
	}}
	recs := Generate(makeEvents(1, "task", "old-model", 1_000_000, 100_000, 0, false, "success", 0), pack)
	if _, ok := findRule(recs, RuleLosslessUpgrade, "task / old-model"); !ok {
		t.Fatalf("expected lossless replacement recommendation, got %+v", recs)
	}
	if _, ok := findRule(recs, RuleDeprecatedModel, "task / old-model"); ok {
		t.Fatalf("deprecation should not duplicate its preferred lossless replacement: %+v", recs)
	}
}

func TestUS4_ProviderSpecificRecommendationGrouping(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"openai/shared": {Provider: "openai", Tier: "flagship", InputPer1M: 10, OutputPer1M: 20, DowngradeCandidates: []string{"openai/cheap"}},
		"openai/cheap":  {Provider: "openai", Tier: "mini", InputPer1M: 1, OutputPer1M: 2},
		"azure/shared": {Provider: "azure", Tier: "flagship", InputPer1M: 10, OutputPer1M: 20,
			DowngradeCandidates: []string{"azure/cheap"}},
		"azure/cheap": {Provider: "azure", Tier: "mini", InputPer1M: 1, OutputPer1M: 2},
	}}
	events := makeEvents(10, "task", "shared", 1000, 100, 0, false, "success", 0)
	for i := range events {
		if i%2 == 0 {
			events[i].Provider = "openai"
		} else {
			events[i].Provider = "azure"
		}
	}
	recs := Generate(events, pack)
	if len(recs) != 0 {
		t.Fatalf("events across providers should not combine into one threshold-reaching group: %+v", recs)
	}
}

func TestUS5_CrossProviderSwitchSavingsAndCachingFallback(t *testing.T) {
	withCache := 0.25
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"expensive":           {Provider: "openai", Tier: "flagship", InputPer1M: 10, OutputPer1M: 20, CachedInputPer1M: floatPtr(1), SupportsPromptCaching: true, CanonicalModel: "same-weights"},
		"together/economical": {Provider: "together", Tier: "flagship", InputPer1M: 1, OutputPer1M: 2, CanonicalModel: "same-weights"},
		"vertex/economical":   {Provider: "vertex", Tier: "flagship", InputPer1M: 3, OutputPer1M: 6, CachedInputPer1M: &withCache, SupportsPromptCaching: true, CanonicalModel: "same-weights"},
	}}
	events := makeEvents(10, "batch", "expensive", 1_000_000, 100_000, 500_000, false, "success", 0)
	for i := range events {
		events[i].Provider = "openai"
	}
	recs := NewAccumulatorWithOptions(pack, Options{})
	for _, ev := range events {
		recs.Add(ev)
	}
	built := recs.Build()
	switchRec, ok := findRule(built, RuleCrossProviderSwitch, "batch / expensive")
	if !ok || switchRec.Tier != 2 || !strings.Contains(switchRec.Title, "together") || !strings.Contains(switchRec.Detail, "Same canonical model weights") {
		t.Fatalf("expected Tier 2 switch to cheaper uncached provider, got %+v", built)
	}
	if switchRec.EstSavingsUSD == nil || *switchRec.EstSavingsUSD < 1 || switchRec.EstSavingsPct == nil || *switchRec.EstSavingsPct < 15 {
		t.Fatalf("switch must meet absolute and percentage thresholds: %+v", switchRec)
	}

	// A very cheap uncached candidate can still be more expensive than the
	// current cached workload. Cached input must be charged at candidate input price.
	noSavingsPack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"cached-current":   {Provider: "openai", Tier: "mid", InputPer1M: 2, OutputPer1M: 8, CachedInputPer1M: floatPtr(0.1), SupportsPromptCaching: true, CanonicalModel: "cache-case"},
		"cheap-list-price": {Provider: "together", Tier: "mid", InputPer1M: 0.5, OutputPer1M: 8, CanonicalModel: "cache-case"},
	}}
	cachedEvents := makeEvents(10, "rag", "cached-current", 1_000_000, 0, 900_000, false, "success", 0)
	for i := range cachedEvents {
		cachedEvents[i].Provider = "openai"
	}
	if _, ok := findRule(Generate(cachedEvents, noSavingsPack), RuleCrossProviderSwitch, "rag / cached-current"); ok {
		t.Fatal("uncached cheaper list price must not produce false savings for cached traffic")
	}
}

func TestUS5_CrossProviderFilters(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"bedrock/current": {Provider: "bedrock", Tier: "mid", InputPer1M: 10, OutputPer1M: 20, CanonicalModel: "cloud-weights"},
		"vertex/alt":      {Provider: "vertex", Tier: "mid", InputPer1M: 1, OutputPer1M: 2, CanonicalModel: "cloud-weights"},
		"together/alt":    {Provider: "together", Tier: "mid", InputPer1M: 0.5, OutputPer1M: 1, CanonicalModel: "cloud-weights"},
		"openrouter/alt":  {Provider: "openrouter", Tier: "mid", InputPer1M: 0.25, OutputPer1M: 1, CanonicalModel: "cloud-weights"},
	}}
	events := makeEvents(10, "task", "current", 1_000_000, 100_000, 0, false, "success", 0)
	for i := range events {
		events[i].Provider = "bedrock"
	}

	excluded := NewAccumulatorWithOptions(pack, Options{ExcludeProviders: []string{"VERTEX", " together "}})
	for _, ev := range events {
		excluded.Add(ev)
	}
	rec, ok := findRule(excluded.Build(), RuleCrossProviderSwitch, "task / current")
	if !ok || !strings.Contains(rec.Title, "openrouter") {
		t.Fatalf("excluded providers should not be selected: %+v", excluded.Build())
	}

	blocked := NewAccumulatorWithOptions(pack, Options{ExcludeProviders: []string{"vertex", "together", "openrouter"}})
	for _, ev := range events {
		blocked.Add(ev)
	}
	if _, ok := findRule(blocked.Build(), RuleCrossProviderSwitch, "task / current"); ok {
		t.Fatal("no eligible candidates should mean no recommendation")
	}

	filteredSource := NewAccumulatorWithOptions(pack, Options{ExcludeProviders: []string{"bedrock"}})
	for _, ev := range events {
		filteredSource.Add(ev)
	}
	if _, ok := findRule(filteredSource.Build(), RuleCrossProviderSwitch, "task / current"); ok {
		t.Fatal("excluded source providers should not emit cross-provider recommendations")
	}
}

func TestUS5_CrossProviderSkipsDeprecatedTarget(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"current": {Provider: "openai", Tier: "mid", InputPer1M: 10, OutputPer1M: 20, CanonicalModel: "weights"},
		"retired": {Provider: "together", Tier: "mid", InputPer1M: 0.1, OutputPer1M: 0.2, CanonicalModel: "weights", Status: "deprecated"},
	}}
	events := makeEvents(10, "agent", "current", 1_000_000, 100_000, 0, false, "success", 0)
	for i := range events {
		events[i].Provider = "openai"
	}
	if _, ok := findRule(Generate(events, pack), RuleCrossProviderSwitch, "agent / current"); ok {
		t.Fatal("do not recommend switching to a deprecated provider/model entry")
	}
}

func TestUS5_CrossProviderThresholdBoundaries(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"from": {Provider: "openai", Tier: "mid", InputPer1M: 10, OutputPer1M: 10, CanonicalModel: "same"},
		"to":   {Provider: "together", Tier: "mid", InputPer1M: 9, OutputPer1M: 9, CanonicalModel: "same"},
	}}
	tooFew := makeEvents(9, "task", "from", 1_000_000, 0, 0, false, "success", 0)
	for i := range tooFew {
		tooFew[i].Provider = "openai"
	}
	if _, ok := findRule(Generate(tooFew, pack), RuleCrossProviderSwitch, "task / from"); ok {
		t.Fatal("9 calls must not reach cross-provider recommendation threshold")
	}
	lowSavings := makeEvents(10, "task", "from", 100_000, 0, 0, false, "success", 0)
	for i := range lowSavings {
		lowSavings[i].Provider = "openai"
	}
	if _, ok := findRule(Generate(lowSavings, pack), RuleCrossProviderSwitch, "task / from"); ok {
		t.Fatal("savings below $1 must not trigger cross-provider suggestion")
	}
}

func TestLosslessUpgradeSamePriceAndDeprecatedFallback(t *testing.T) {
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"claude-sonnet-5-6": {
			Provider: "anthropic", Tier: "mid", InputPer1M: 3, OutputPer1M: 15,
			ModelFamily: "anthropic/claude-sonnet", LosslessReplacement: "claude-sonnet-5-7",
		},
		"claude-sonnet-5-7": {
			Provider: "anthropic", Tier: "mid", InputPer1M: 3, OutputPer1M: 15,
			ModelFamily: "anthropic/claude-sonnet",
		},
		"deprecated-same-price": {
			Provider: "anthropic", Tier: "mid", InputPer1M: 3, OutputPer1M: 15,
			Status: "deprecated", LosslessReplacement: "claude-sonnet-5-7",
		},
		"deprecated-pricier-repl": {
			Provider: "anthropic", Tier: "mid", InputPer1M: 2, OutputPer1M: 10,
			Status: "deprecated", LosslessReplacement: "claude-sonnet-5-7",
		},
		"active-pricier-repl": {
			Provider: "anthropic", Tier: "mid", InputPer1M: 2, OutputPer1M: 10,
			LosslessReplacement: "claude-sonnet-5-7",
		},
	}}

	makeAnthropic := func(model string, n int) []event.Event {
		evs := makeEvents(n, "chat", model, 1000, 500, 0, false, "success", 0)
		for i := range evs {
			evs[i].Provider = "anthropic"
		}
		return evs
	}

	// Same-price compatible replacement emits Tier 1 lossless_upgrade without savings numbers.
	recs := Generate(makeAnthropic("claude-sonnet-5-6", 10), pack)
	r, ok := findRule(recs, RuleLosslessUpgrade, "chat / claude-sonnet-5-6")
	if !ok || r.Tier != 1 {
		t.Fatalf("expected Tier 1 same-price lossless_upgrade, got %+v", recs)
	}
	if r.EstSavingsUSD != nil || r.EstSavingsPct != nil {
		t.Fatalf("expected nil savings for same-price upgrade, got %+v", r)
	}
	if !strings.Contains(r.Title, "same-price upgrade") || !strings.Contains(r.Detail, "anthropic/claude-sonnet") {
		t.Fatalf("unexpected same-price upgrade copy: title=%q detail=%q", r.Title, r.Detail)
	}

	// Deprecated model with same-price compatible replacement emits lossless_upgrade (not double-skipped).
	depSame := Generate(makeAnthropic("deprecated-same-price", 10), pack)
	if !hasRule(depSame, RuleLosslessUpgrade) || hasRule(depSame, RuleDeprecatedModel) {
		t.Fatalf("expected lossless_upgrade without duplicate deprecated_model, got %+v", depSame)
	}

	// Deprecated model with more expensive replacement emits deprecated_model (not double-skipped).
	depPricier := Generate(makeAnthropic("deprecated-pricier-repl", 10), pack)
	if !hasRule(depPricier, RuleDeprecatedModel) || hasRule(depPricier, RuleLosslessUpgrade) {
		t.Fatalf("expected deprecated_model fallback for pricier replacement, got %+v", depPricier)
	}

	// Non-deprecated model with more expensive replacement emits neither.
	activePricier := Generate(makeAnthropic("active-pricier-repl", 10), pack)
	if hasRule(activePricier, RuleLosslessUpgrade) || hasRule(activePricier, RuleDeprecatedModel) {
		t.Fatalf("did not expect upgrade or deprecation rule, got %+v", activePricier)
	}
}

func TestRule_DowngradeCandidate_PrefersActiveOverDeprecated(t *testing.T) {
	pack := &intel.Pack{
		PackVersion: "test",
		Currency:    "USD",
		Models: map[string]intel.ModelSpec{
			"flagship": {
				Provider:            "anthropic",
				Tier:                "flagship",
				InputPer1M:          10.0,
				OutputPer1M:         50.0,
				DowngradeCandidates: []string{"old-mini", "active-mini"},
			},
			"old-mini": {
				Provider:    "anthropic",
				Tier:        "mini",
				InputPer1M:  0.5,
				OutputPer1M: 1.0,
				Status:      "deprecated",
			},
			"active-mini": {
				Provider:    "anthropic",
				Tier:        "mini",
				InputPer1M:  1.0,
				OutputPer1M: 5.0,
			},
		},
	}
	events := makeEvents(10, "triage", "flagship", 1000, 100, 0, false, "success", 0)
	for i := range events {
		events[i].Provider = "anthropic"
	}
	recs := Generate(events, pack)
	rec, ok := findRule(recs, RuleDowngradeCandidate, "triage / flagship")
	if !ok {
		t.Fatalf("expected downgrade_candidate recommendation, got %+v", recs)
	}
	if !strings.Contains(rec.Title, "active-mini") || strings.Contains(rec.Title, "old-mini") {
		t.Fatalf("expected active-mini to be preferred over deprecated old-mini, got %q", rec.Title)
	}
}

func floatPtr(v float64) *float64 { return &v }
