package render

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
)

func strPtr(s string) *string { return &s }
func int64Ptr(n int64) *int64 { return &n }

func sampleReport(groupBy analyze.GroupBy, skipped int, withUnpriced bool) analyze.Report {
	t1 := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 23, 16, 10, 0, 0, time.UTC)
	events := []event.Event{
		{
			EventID:       "1",
			TS:            t1,
			AppID:         "bot",
			Provider:      "openai",
			Model:         "gpt-4.1",
			TokensIn:      1_000_000,
			TokensOut:     200_000,
			Feature:       strPtr("refund-reply"),
			OutcomeStatus: strPtr("success"),
		},
		{
			EventID:       "2",
			TS:            t2,
			AppID:         "bot",
			Provider:      "openai",
			Model:         "gpt-4.1-mini",
			TokensIn:      500_000,
			TokensOut:     100_000,
			TokensCached:  int64Ptr(150_000),
			OutcomeStatus: strPtr("error"),
		},
	}
	if withUnpriced {
		events = append(events, event.Event{
			EventID:       "3",
			TS:            t2,
			AppID:         "bot",
			Provider:      "custom",
			Model:         "mystery-model",
			TokensIn:      1000,
			TokensOut:     500,
			Feature:       strPtr("beta"),
			OutcomeStatus: strPtr("timeout"),
		})
	}
	return analyze.Run(".ashline/events.jsonl", events, skipped, groupBy)
}

func TestWriteTable_MatchesDXSpec(t *testing.T) {
	var buf bytes.Buffer
	rep := sampleReport(analyze.GroupByFeature, 2, true)
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(table) error: %v", err)
	}
	out := buf.String()

	for _, want := range []string{
		"Ashline Cost Attribution  |  2026-12-16 00:00Z .. 2026-12-23 16:10Z",
		"Source: .ashline/events.jsonl  |  Grouped by: feature  |  Currency: USD",
		"FEATURE",
		"CALLS",
		"TOKENS (IN/OUT)",
		"CACHED",
		"EST. COST",
		"SHARE",
		"refund-reply",
		"(unattributed)",
		"beta",
		"n/a",
		"TOTAL",
		"Summary",
		"Skipped: 2 invalid lines",
		"Unpriced models: mystery-model",
		"Recommendations (next iteration: pull-only model intel pack)",
		"[Tier 1] Lossless upgrades, caching & batching rules — coming soon",
		"[Tier 2] High-ROI downgrade candidates (verify quality first) — coming soon",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q\n---\n%s", want, out)
		}
	}
}

func TestWriteTable_ModelAndFeatureModelHeaders(t *testing.T) {
	var bufModel bytes.Buffer
	if err := Write(&bufModel, sampleReport(analyze.GroupByModel, 0, false), FormatTable); err != nil {
		t.Fatalf("Write(model) error: %v", err)
	}
	if !strings.Contains(bufModel.String(), "MODEL") || !strings.Contains(bufModel.String(), "PROVIDER") {
		t.Fatalf("model table missing MODEL/PROVIDER headers:\n%s", bufModel.String())
	}
	if strings.Contains(bufModel.String(), "Skipped:") {
		t.Fatalf("should omit Skipped line when 0:\n%s", bufModel.String())
	}
	if strings.Contains(bufModel.String(), "Unpriced models:") {
		t.Fatalf("should omit Unpriced models line when none:\n%s", bufModel.String())
	}

	var bufFM bytes.Buffer
	if err := Write(&bufFM, sampleReport(analyze.GroupByFeatureModel, 0, false), FormatTable); err != nil {
		t.Fatalf("Write(feature,model) error: %v", err)
	}
	fmOut := bufFM.String()
	for _, h := range []string{"FEATURE", "MODEL", "PROVIDER"} {
		if !strings.Contains(fmOut, h) {
			t.Fatalf("feature,model table missing %q:\n%s", h, fmOut)
		}
	}
}

func TestWriteTable_EmptyReport(t *testing.T) {
	var buf bytes.Buffer
	rep := analyze.Run("empty.jsonl", nil, 1, analyze.GroupByFeature)
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(empty) error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "No valid usage events found in empty.jsonl.") {
		t.Fatalf("unexpected empty table output:\n%s", out)
	}
	if !strings.Contains(out, "Skipped: 1 invalid line") {
		t.Fatalf("expected singular skipped message:\n%s", out)
	}
}

func TestWriteJSON(t *testing.T) {
	var buf bytes.Buffer
	rep := sampleReport(analyze.GroupByFeature, 1, true)
	if err := Write(&buf, rep, FormatJSON); err != nil {
		t.Fatalf("Write(json) error: %v", err)
	}

	var decoded analyze.Report
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, buf.String())
	}
	if decoded.Source != ".ashline/events.jsonl" || decoded.Currency != "USD" || decoded.SkippedLines != 1 {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
	if len(decoded.UnpricedModels) != 1 || decoded.UnpricedModels[0] != "mystery-model" {
		t.Fatalf("unexpected unpriced models in json: %v", decoded.UnpricedModels)
	}
}
