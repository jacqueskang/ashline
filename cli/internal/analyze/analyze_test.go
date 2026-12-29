package analyze

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func strPtr(s string) *string { return &s }
func int64Ptr(n int64) *int64 { return &n }

func sampleEvents() []event.Event {
	t1 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	t4 := time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC)

	return []event.Event{
		{
			EventID:       "e1",
			TS:            t2,
			AppID:         "app",
			Provider:      "openai",
			Model:         "gpt-4.1", // $2 / $0.50 / $8
			TokensIn:      1_000_000,
			TokensOut:     100_000,
			Feature:       strPtr("alpha"),
			OutcomeStatus: strPtr("success"),
		},
		{
			EventID:       "e2",
			TS:            t1,
			AppID:         "app",
			Provider:      "openai",
			Model:         "gpt-4.1-mini", // $0.40 / $0.10 / $1.60
			TokensIn:      1_000_000,
			TokensOut:     200_000,
			TokensCached:  int64Ptr(500_000),
			Feature:       strPtr("beta"),
			OutcomeStatus: strPtr("error"),
		},
		{
			EventID:       "e3",
			TS:            t3,
			AppID:         "app",
			Provider:      "openai",
			Model:         "gpt-4o-mini", // $0.15 / $0.075 / $0.60
			TokensIn:      500_000,
			TokensOut:     100_000,
			Feature:       nil, // (unattributed)
			OutcomeStatus: strPtr("timeout"),
		},
		{
			EventID:       "e4",
			TS:            t4,
			AppID:         "app",
			Provider:      "custom",
			Model:         "mystery-z",
			TokensIn:      10_000,
			TokensOut:     5_000,
			Feature:       strPtr("gamma"),
			OutcomeStatus: strPtr("cancelled"),
		},
		{
			EventID:       "e5",
			TS:            t4,
			AppID:         "app",
			Provider:      "custom",
			Model:         "mystery-a",
			TokensIn:      20_000,
			TokensOut:     5_000,
			Feature:       strPtr("delta"),
			OutcomeStatus: strPtr("success"),
		},
	}
}

func TestRun_GroupByFeatureAndSorting(t *testing.T) {
	rep := Run("test.jsonl", sampleEvents(), 2, GroupByFeature)

	if rep.SkippedLines != 2 {
		t.Fatalf("expected skipped=2, got %d", rep.SkippedLines)
	}
	if rep.Totals.Calls != 5 || rep.Totals.Errors != 1 || rep.Totals.Timeouts != 1 || rep.Totals.Cancelled != 1 {
		t.Fatalf("unexpected totals: %+v", rep.Totals)
	}
	if rep.Unattributed.Calls != 1 {
		t.Fatalf("expected 1 unattributed call, got %d", rep.Unattributed.Calls)
	}
	if !reflect.DeepEqual(rep.UnpricedModels, []string{"mystery-a", "mystery-z"}) {
		t.Fatalf("unexpected unpriced models: %v", rep.UnpricedModels)
	}

	// Deterministic order:
	// Priced desc: alpha ($2.80), beta ($0.57), (unattributed) ($0.135)
	// Unpriced (both 1 call) -> feature asc: delta, gamma
	wantOrder := []string{"alpha", "beta", UnattributedFeature, "delta", "gamma"}
	var gotOrder []string
	for _, r := range rep.Rows {
		gotOrder = append(gotOrder, r.Feature)
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("expected row order %v, got %v", wantOrder, gotOrder)
	}
	if rep.Rows[0].EstCostUSD == nil || *rep.Rows[0].EstCostUSD <= 2.79 || *rep.Rows[0].EstCostUSD >= 2.81 {
		t.Fatalf("unexpected alpha cost: %v", rep.Rows[0].EstCostUSD)
	}
	if rep.Rows[3].Priced || rep.Rows[3].EstCostUSD != nil {
		t.Fatalf("expected delta to be unpriced with nil cost")
	}
}

func TestRun_GroupByModelAndFeatureModel(t *testing.T) {
	events := sampleEvents()[:3] // all priced

	repModel := Run("test.jsonl", events, 0, GroupByModel)
	if len(repModel.Rows) != 3 {
		t.Fatalf("expected 3 model rows, got %d", len(repModel.Rows))
	}
	if repModel.Rows[0].Model != "gpt-4.1" || repModel.Rows[0].Provider != "openai" {
		t.Fatalf("expected top model gpt-4.1/openai, got %+v", repModel.Rows[0])
	}
	if repModel.Rows[0].SharePct == nil {
		t.Fatalf("expected non-nil share_pct when all events priced")
	}

	repFM := Run("test.jsonl", events, 0, GroupByFeatureModel)
	if len(repFM.Rows) != 3 {
		t.Fatalf("expected 3 feature,model rows, got %d", len(repFM.Rows))
	}
	if repFM.Rows[2].Feature != UnattributedFeature || repFM.Rows[2].Model != "gpt-4o-mini" {
		t.Fatalf("unexpected third feature,model row: %+v", repFM.Rows[2])
	}
}

func TestRun_TieBreakByCallsThenKey(t *testing.T) {
	ts := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	events := []event.Event{
		{EventID: "1", TS: ts, AppID: "a", Provider: "openai", Model: "gpt-4o", TokensIn: 0, TokensOut: 0, Feature: strPtr("z-feat")},
		{EventID: "2", TS: ts, AppID: "a", Provider: "openai", Model: "gpt-4o", TokensIn: 0, TokensOut: 0, Feature: strPtr("a-feat")},
		{EventID: "3", TS: ts, AppID: "a", Provider: "openai", Model: "gpt-4o", TokensIn: 0, TokensOut: 0, Feature: strPtr("m-feat")},
		{EventID: "4", TS: ts, AppID: "a", Provider: "openai", Model: "gpt-4o", TokensIn: 0, TokensOut: 0, Feature: strPtr("m-feat")},
	}
	rep := Run("tie.jsonl", events, 0, GroupByFeature)
	want := []string{"m-feat", "a-feat", "z-feat"}
	var got []string
	for _, r := range rep.Rows {
		got = append(got, r.Feature)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected tie-break order %v, got %v", want, got)
	}
}

func TestParseGroupBy(t *testing.T) {
	for _, ok := range []string{"feature", "model", "feature,model", "app_id", "team", "env", "app_id,feature", "team,env,model"} {
		if _, err := ParseGroupBy(ok); err != nil {
			t.Errorf("expected %q to be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "unknown", "feature,feature", "feature,bogus"} {
		if _, err := ParseGroupBy(bad); err == nil {
			t.Errorf("expected invalid --by error for %q", bad)
		}
	}
}

func TestRun_AccountsForTokensCacheWrite(t *testing.T) {
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	cacheRead := int64(500_000)
	cacheWrite := int64(200_000)
	events := []event.Event{
		{
			EventID:          "cw-1",
			TS:               ts,
			AppID:            "docs-app",
			Provider:         "anthropic",
			Model:            "claude-3-5-sonnet-20241022",
			TokensIn:         1_000_000, // 300k uncached + 500k read + 200k write
			TokensOut:        100_000,
			TokensCached:     &cacheRead,
			TokensCacheWrite: &cacheWrite,
			Feature:          strPtr("doc-summary"),
		},
	}
	rep := Run("cw.jsonl", events, 0, GroupByFeature)
	// 0.3*3.00 + 0.5*0.30 + 0.2*3.75 + 0.1*15.00 = 0.90 + 0.15 + 0.75 + 1.50 = 3.30
	want := 3.30
	if rep.Totals.EstCostUSD == nil || math.Abs(*rep.Totals.EstCostUSD-want) > 1e-12 {
		t.Fatalf("expected EstCostUSD=%.12f, got %v", want, rep.Totals.EstCostUSD)
	}
}

func TestRunWithIntel_LongContextTierCost(t *testing.T) {
	threshold := int64(100)
	longInput, longOutput := 3.0, 5.0
	pack := &intel.Pack{Currency: "USD", Models: map[string]intel.ModelSpec{
		"long-model": {
			Provider: "openai", InputPer1M: 1, OutputPer1M: 2,
			LongContextThresholdTokens: &threshold,
			LongContextInputPer1M:      &longInput, LongContextOutputPer1M: &longOutput,
		},
	}}
	events := []event.Event{{
		TS:       time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC),
		Provider: "openai", Model: "long-model", TokensIn: 101, TokensOut: 10,
	}}
	report := RunWithIntel("tier.jsonl", events, 0, GroupByFeature, pack, intel.SourceFile)
	if report.Totals.EstCostUSD == nil || math.Abs(*report.Totals.EstCostUSD-0.000353) > 1e-12 {
		t.Fatalf("analysis total did not apply long-context rates: %+v", report.Totals)
	}
}

func TestRun_PrefersProviderSpecificIntelPricing(t *testing.T) {
	ts := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	pack := &intel.Pack{Currency: intel.CurrencyUSD, Models: map[string]intel.ModelSpec{
		"openai/shared": {Provider: "openai", InputPer1M: 2, OutputPer1M: 8},
		"azure/shared":  {Provider: "azure", InputPer1M: 3, OutputPer1M: 12},
	}}
	events := []event.Event{
		{EventID: "openai", TS: ts, Provider: "openai", Model: "shared", TokensIn: 1_000_000, TokensOut: 100_000},
		{EventID: "azure", TS: ts, Provider: "azure", Model: "shared", TokensIn: 1_000_000, TokensOut: 100_000},
	}
	report := RunWithIntel("test.jsonl", events, 0, GroupByModel, pack, intel.SourceFile)
	if len(report.Rows) != 2 {
		t.Fatalf("expected two provider/model rows, got %+v", report.Rows)
	}
	for _, row := range report.Rows {
		if row.EstCostUSD == nil {
			t.Fatalf("expected priced row: %+v", row)
		}
		want := 2.8
		if row.Provider == "azure" {
			want = 4.2
		}
		if math.Abs(*row.EstCostUSD-want) > 1e-12 {
			t.Errorf("provider %q cost = %v, want %v", row.Provider, *row.EstCostUSD, want)
		}
	}
}
