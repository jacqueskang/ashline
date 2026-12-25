package recommend

import (
	"math"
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

func makeEvents(n int, feature, model string, in, out, cached int64, isStream bool, outcome string, retries int64) []event.Event {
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
			Feature:       strPtr(feature),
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
	pack := intel.Embedded()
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
		SchemaVersion: "1",
		PackVersion:   "test",
		Currency:      "USD",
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

	// Same-price replacement (claude-3-5-sonnet-20241022 -> claude-sonnet-4-5) should NOT trigger.
	samePrice := makeEvents(1, "docs", "claude-3-5-sonnet-20241022", 100_000, 100_000, 0, false, "success", 0)
	if _, ok := findRule(Generate(samePrice, pack), RuleLosslessUpgrade, "docs / claude-3-5-sonnet-20241022"); ok {
		t.Fatalf("same-price replacement should not trigger lossless_upgrade")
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

func TestRule_RetryErrorWaste(t *testing.T) {
	pack := intel.Embedded()

	// Trigger by error count >= 3 and fail rate >= 5%.
	events := append(
		makeEvents(3, "ingest", "unknown-model", 100, 50, 0, false, "error", 0),
		makeEvents(17, "ingest", "unknown-model", 100, 50, 0, false, "success", 0)...,
	)
	recs := Generate(events, pack)
	r, ok := findRule(recs, RuleRetryErrorWaste, "ingest / unknown-model")
	if !ok {
		t.Fatalf("expected retry_error_waste trigger (3/20 = 15%%), got %+v", recs)
	}
	if r.Tier != 1 || r.EstSavingsUSD != nil || r.EstSavingsPct != nil {
		t.Fatalf("expected nil savings for retry_error_waste, got %+v", r)
	}

	// Trigger by total retry_count >= 5 even with 0 errors.
	retriesOnly := makeEvents(5, "sync", "gpt-4.1-mini", 100, 50, 0, false, "success", 1)
	if _, ok := findRule(Generate(retriesOnly, pack), RuleRetryErrorWaste, "sync / gpt-4.1-mini"); !ok {
		t.Fatalf("expected retry_error_waste trigger for total retry_count=5")
	}

	// Boundary: 3 errors out of 100 (3% < 5%) and 0 retries -> should NOT trigger.
	lowRate := append(
		makeEvents(3, "quiet", "gpt-4.1-mini", 100, 50, 0, false, "error", 0),
		makeEvents(97, "quiet", "gpt-4.1-mini", 100, 50, 0, false, "success", 0)...,
	)
	if _, ok := findRule(Generate(lowRate, pack), RuleRetryErrorWaste, "quiet / gpt-4.1-mini"); ok {
		t.Fatalf("3%% fail rate should not trigger retry_error_waste")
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
	tooStream := append(
		makeEvents(44, "live", "gpt-4.1", 2000, 500, 0, false, "success", 0),
		makeEvents(6, "live", "gpt-4.1", 2000, 500, 0, true, "success", 0)...,
	)
	if _, ok := findRule(Generate(tooStream, pack), RuleBatchAPI, "live / gpt-4.1"); ok {
		t.Errorf("88%% non-streaming should not trigger batch_api")
	}
}

func TestRule_DowngradeCandidate(t *testing.T) {
	pack := intel.Embedded()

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

func TestDeterministicSortOrder(t *testing.T) {
	pack := intel.Embedded()
	var events []event.Event
	// Generates Tier 1 lossless_upgrade (big), Tier 1 prompt_caching (small), Tier 1 retry_error_waste (nil), Tier 2 downgrade_candidate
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
	g := acc.groups[groupKey{feature: unattributedFeature, model: ev.Model}]
	got := groupCost(g, spec)
	if !almostEqual(got, 3.57) {
		t.Fatalf("expected groupCost 3.57, got %.12f", got)
	}
}
