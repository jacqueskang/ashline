package focus

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func strPtr(s string) *string { return &s }
func int64Ptr(n int64) *int64 { return &n }

func readCSV(t *testing.T, data string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(data))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("failed to parse CSV: %v\n---\n%s", err, data)
	}
	return records
}

func TestWriteCSV_HeaderExactAndNoProviderName(t *testing.T) {
	want := []string{
		"ChargePeriodStart",
		"ChargePeriodEnd",
		"ServiceProviderName",
		"ServiceCategory",
		"ServiceName",
		"ChargeCategory",
		"SkuId",
		"ResourceName",
		"BillingCurrency",
		"BilledCost",
		"EffectiveCost",
		"ConsumedQuantity",
		"ConsumedUnit",
		"Tags",
		"x_AshlineCostBasis",
		"x_AshlineCalls",
		"x_AshlineTokensIn",
		"x_AshlineTokensOut",
		"x_AshlineTokensCached",
	}

	var buf bytes.Buffer
	if err := WriteCSV(&buf, nil, intel.Embedded()); err != nil {
		t.Fatalf("WriteCSV(empty) error: %v", err)
	}

	records := readCSV(t, buf.String())
	if len(records) != 1 {
		t.Fatalf("expected 1 header row for empty input, got %d", len(records))
	}
	if !reflect.DeepEqual(records[0], want) {
		t.Fatalf("header mismatch:\n got: %v\nwant: %v", records[0], want)
	}
	for _, col := range records[0] {
		if col == "ProviderName" {
			t.Fatalf("header must use ServiceProviderName, not deprecated ProviderName")
		}
	}
}

func TestWriteCSV_UTCDayBoundariesAndYearRollover(t *testing.T) {
	// 2026-12-23T00:30:00+02:00 == 2026-12-22T22:30:00Z
	locPlus2 := time.FixedZone("UTC+2", 2*3600)
	tPrevDayUTC := time.Date(2026, 12, 23, 0, 30, 0, 0, locPlus2)
	tYearEnd := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)

	events := []event.Event{
		{
			EventID:   "e-year-end",
			TS:        tYearEnd,
			AppID:     "app",
			Provider:  "OpenAI",
			Model:     "gpt-4.1-mini",
			TokensIn:  1000,
			TokensOut: 500,
		},
		{
			EventID:   "e-prev-utc",
			TS:        tPrevDayUTC,
			AppID:     "app",
			Provider:  "openai",
			Model:     "gpt-4.1-mini",
			TokensIn:  2000,
			TokensOut: 250,
		},
	}

	var buf bytes.Buffer
	if err := WriteCSV(&buf, events, intel.Embedded()); err != nil {
		t.Fatalf("WriteCSV error: %v", err)
	}
	records := readCSV(t, buf.String())
	if len(records) != 3 {
		t.Fatalf("expected 3 rows (header + 2 days), got %d:\n%s", len(records), buf.String())
	}

	// Sorted ascending by ChargePeriodStart.
	r1, r2 := records[1], records[2]
	if r1[0] != "2026-12-22T00:00:00Z" || r1[1] != "2026-12-23T00:00:00Z" {
		t.Errorf("row 1 UTC period mismatch: start=%s end=%s", r1[0], r1[1])
	}
	if r2[0] != "2026-12-31T00:00:00Z" || r2[1] != "2027-01-01T00:00:00Z" {
		t.Errorf("row 2 UTC year rollover mismatch: start=%s end=%s", r2[0], r2[1])
	}
	// Provider normalized to lowercase.
	if r2[2] != "openai" || r2[6] != "openai:gpt-4.1-mini" {
		t.Errorf("row 2 provider normalization mismatch: provider=%q sku=%q", r2[2], r2[6])
	}
}

func TestWriteCSV_MultiDimensionalAggregationAndTagsOrder(t *testing.T) {
	ts1 := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	ts2 := time.Date(2026, 12, 23, 19, 30, 0, 0, time.UTC)

	events := []event.Event{
		{
			EventID:      "1",
			TS:           ts1,
			AppID:        "bot",
			Feature:      strPtr("rag"),
			Team:         strPtr("platform"),
			Env:          strPtr("prod"),
			Provider:     "openai",
			Model:        "gpt-4.1",
			TokensIn:     10_000,
			TokensOut:    2_000,
			TokensCached: int64Ptr(4_000),
		},
		{
			EventID:      "2",
			TS:           ts2,
			AppID:        "bot",
			Feature:      strPtr("rag"),
			Team:         strPtr("platform"),
			Env:          strPtr("prod"),
			Provider:     "openai",
			Model:        "gpt-4.1",
			TokensIn:     5_000,
			TokensOut:    1_000,
			TokensCached: int64Ptr(1_000),
		},
		{
			// Same day, different env -> separate row.
			EventID:   "3",
			TS:        ts2,
			AppID:     "bot",
			Feature:   strPtr("rag"),
			Team:      strPtr("platform"),
			Env:       strPtr("staging"),
			Provider:  "openai",
			Model:     "gpt-4.1",
			TokensIn:  1_000,
			TokensOut: 500,
		},
		{
			// Only app_id set; empty optional tags omitted.
			EventID:   "4",
			TS:        ts1,
			AppID:     "bot",
			Feature:   strPtr(""),
			Provider:  "openai",
			Model:     "gpt-4.1",
			TokensIn:  2_000,
			TokensOut: 1_000,
		},
	}

	var buf bytes.Buffer
	if err := WriteCSV(&buf, events, intel.Embedded()); err != nil {
		t.Fatalf("WriteCSV error: %v", err)
	}
	records := readCSV(t, buf.String())
	if len(records) != 4 {
		t.Fatalf("expected 4 rows (header + 3 rollups), got %d:\n%s", len(records), buf.String())
	}

	// Verify deterministic tag order and sorting by Tags:
	// `{"app_id":"bot","feature":"rag","team":"platform","env":"prod"}`
	// `{"app_id":"bot","feature":"rag","team":"platform","env":"staging"}`
	// `{"app_id":"bot"}`  ('}' > ',' in ASCII so last).
	wantTags := []string{
		`{"app_id":"bot","feature":"rag","team":"platform","env":"prod"}`,
		`{"app_id":"bot","feature":"rag","team":"platform","env":"staging"}`,
		`{"app_id":"bot"}`,
	}
	for i, wt := range wantTags {
		got := records[i+1][13]
		if got != wt {
			t.Errorf("row %d Tags mismatch:\n got: %s\nwant: %s", i+1, got, wt)
		}
		var parsed map[string]string
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Errorf("row %d Tags is invalid JSON %q: %v", i+1, got, err)
		}
	}

	// Check aggregated row (row 1: prod rag).
	r := records[1]
	if r[3] != "AI and Machine Learning" || r[4] != "LLM API" || r[5] != "Usage" {
		t.Errorf("static FOCUS columns mismatch: %v", r[3:6])
	}
	if r[7] != "bot" || r[8] != "USD" || r[9] != "" {
		t.Errorf("resource/currency/billed mismatch: %v", r[7:10])
	}
	if r[11] != "18000" || r[12] != "Tokens" {
		t.Errorf("consumed quantity/unit mismatch: qty=%s unit=%s", r[11], r[12])
	}
	if r[14] != "estimated" || r[15] != "2" || r[16] != "15000" || r[17] != "3000" || r[18] != "5000" {
		t.Errorf("ashline extension columns mismatch: %v", r[14:19])
	}

	// Check exact cost calculation against intel.Embedded() for gpt-4.1.
	c1, _ := intel.Embedded().EstimateCost("gpt-4.1", 10_000, 2_000, 4_000)
	c2, _ := intel.Embedded().EstimateCost("gpt-4.1", 5_000, 1_000, 1_000)
	wantCost := formatCostUSD(c1 + c2)
	if r[10] != wantCost {
		t.Errorf("EffectiveCost mismatch: got %s want %s", r[10], wantCost)
	}
}

func TestWriteCSV_UnpricedAndPartialBasis(t *testing.T) {
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	// Fully unpriced model via BuildRows + WriteCSV.
	unpricedEvents := []event.Event{
		{
			EventID:   "u1",
			TS:        ts,
			AppID:     "lab",
			Provider:  "custom",
			Model:     "unknown-llm",
			TokensIn:  300,
			TokensOut: 100,
		},
	}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, unpricedEvents, intel.Embedded()); err != nil {
		t.Fatalf("WriteCSV(unpriced) error: %v", err)
	}
	records := readCSV(t, buf.String())
	if len(records) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(records))
	}
	ur := records[1]
	if ur[9] != "" || ur[10] != "" || ur[14] != CostBasisUnpriced {
		t.Errorf("unpriced row mismatch: BilledCost=%q EffectiveCost=%q basis=%q", ur[9], ur[10], ur[14])
	}
	if ur[11] != "400" || ur[15] != "1" {
		t.Errorf("unpriced quantity/calls mismatch: qty=%s calls=%s", ur[11], ur[15])
	}

	// Partial pricing within a single rollup bucket.
	partialEvents := []event.Event{
		{
			EventID:   "p1",
			TS:        ts,
			AppID:     "lab",
			Provider:  "openai",
			Model:     "gpt-4.1",
			TokensIn:  1000,
			TokensOut: 500,
		},
		{
			EventID:   "p2",
			TS:        ts,
			AppID:     "lab",
			Provider:  "openai",
			Model:     "gpt-4.1",
			TokensIn:  2000,
			TokensOut: 500,
		},
	}
	rows, err := buildRowsWithPricer(partialEvents, func(ev event.Event) (float64, bool) {
		if ev.EventID == "p1" {
			return 0.062, true
		}
		return 0, false
	})
	if err != nil {
		t.Fatalf("buildRowsWithPricer error: %v", err)
	}
	buf.Reset()
	if err := writeRowsCSV(&buf, rows); err != nil {
		t.Fatalf("writeRowsCSV error: %v", err)
	}
	records = readCSV(t, buf.String())
	if len(records) != 2 {
		t.Fatalf("expected 2 rows for partial, got %d", len(records))
	}
	pr := records[1]
	if pr[9] != "" || pr[10] != "0.062000" || pr[14] != CostBasisPartial {
		t.Errorf("partial row mismatch: BilledCost=%q EffectiveCost=%q basis=%q", pr[9], pr[10], pr[14])
	}
	if pr[11] != "4000" || pr[15] != "2" || pr[16] != "3000" || pr[17] != "1000" {
		t.Errorf("partial totals mismatch: %v", pr[11:])
	}
}

func TestWriteCSV_AccountsForTokensCacheWrite(t *testing.T) {
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	events := []event.Event{
		{
			EventID:          "cw-1",
			TS:               ts,
			AppID:            "docs",
			Feature:          strPtr("summary"),
			Provider:         "anthropic",
			Model:            "claude-sonnet-4-5",
			TokensIn:         1_000_000, // 300k uncached + 500k read + 200k write
			TokensOut:        100_000,
			TokensCached:     int64Ptr(500_000),
			TokensCacheWrite: int64Ptr(200_000),
		},
	}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, events, intel.Embedded()); err != nil {
		t.Fatalf("WriteCSV error: %v", err)
	}
	records := readCSV(t, buf.String())
	if len(records) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(records))
	}
	// 0.3*3.00 + 0.5*0.30 + 0.2*3.75 + 0.1*15.00 = 3.30
	if records[1][10] != "3.300000" {
		t.Fatalf("expected EffectiveCost 3.300000, got %s", records[1][10])
	}
}

func TestBuildRows_LongContextTierCost(t *testing.T) {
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
	rows, err := BuildRows(events, pack)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].EffectiveCost != "0.000353" {
		t.Fatalf("FOCUS row did not apply long-context rates: %+v", rows)
	}
}
