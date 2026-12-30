package render

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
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
			Agent:         strPtr("refund-reply"),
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
			Agent:         strPtr("beta"),
			OutcomeStatus: strPtr("timeout"),
		})
	}
	return analyze.Run(".ashline/events.jsonl", events, skipped, groupBy)
}

func TestWriteTable_MatchesDXSpec(t *testing.T) {
	var buf bytes.Buffer
	rep := sampleReport(analyze.GroupByAgent, 2, true)
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(table) error: %v", err)
	}
	out := buf.String()

	for _, want := range []string{
		"Ashline Cost Attribution  |  2026-12-16 00:00Z .. 2026-12-23 16:10Z",
		"Source: .ashline/events.jsonl  |  Grouped by: agent  |  Currency: USD",
		"AGENT",
		"CALLS",
		"TOKENS (IN/OUT)",
		"CACHED",
		"EST. COST",
		"SHARE",
		"refund-reply",
		"(unnamed)",
		"beta",
		"n/a",
		"TOTAL",
		"Summary",
		"Skipped: 2 invalid records",
		"Unpriced models: mystery-model",
		"Intel: " + intel.Embedded().PackVersion + " (embedded)",
		"Recommendations",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q\n---\n%s", want, out)
		}
	}
	if strings.Contains(out, "coming soon") {
		t.Errorf("table output should not contain legacy coming soon placeholder:\n%s", out)
	}
}

func TestWriteTable_WithRecommendations(t *testing.T) {
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var events []event.Event
	for i := 0; i < 12; i++ {
		events = append(events, event.Event{
			EventID:       "r",
			TS:            ts,
			AppID:         "bot",
			Provider:      "openai",
			Model:         "gpt-4o",
			TokensIn:      2000,
			TokensOut:     150,
			TokensCached:  int64Ptr(0),
			Agent:         strPtr("support-reply"),
			OutcomeStatus: strPtr("success"),
		})
	}
	rep := analyze.Run("events.jsonl", events, 0, analyze.GroupByAgent)
	var buf bytes.Buffer
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(table) error: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Intel: " + intel.Embedded().PackVersion + " (embedded)",
		"Tier 1 recommendations (safe quick wins)",
		"Tier 2 recommendations (verify quality first)",
		"AGENT",
		"ACTION",
		"EST. SAVINGS",
		"[ASH101] Switch gpt-4o → gpt-4.1",
		"[ASH103] Enable prompt caching",
		"[ASH201] Downgrade gpt-4o → ",
		"Tip: use --format json for full details",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q\n---\n%s", want, out)
		}
	}

	for _, tc := range []struct {
		groupBy analyze.GroupBy
		cost    string
		recs    string
	}{
		{analyze.GroupByAppModel, "APP_ID MODEL PROVIDER", "APP_ID MODEL PROVIDER"},
		{analyze.GroupByAgentModel, "AGENT MODEL PROVIDER", "AGENT MODEL PROVIDER"},
		{"app_id", "APP_ID", "APP_ID MODEL PROVIDER"},
		{"env,agent", "ENV AGENT", "ENV AGENT MODEL PROVIDER"},
		{"model,env", "MODEL PROVIDER ENV", "MODEL PROVIDER ENV"},
	} {
		t.Run(string(tc.groupBy), func(t *testing.T) {
			report := analyze.Run("events.jsonl", events, 0, tc.groupBy)
			var output bytes.Buffer
			if err := Write(&output, report, FormatTable); err != nil {
				t.Fatal(err)
			}
			var costHeader string
			recommendationHeaders := 0
			for _, line := range strings.Split(output.String(), "\n") {
				if strings.Contains(line, "TOKENS (IN/OUT)") {
					costHeader = line
					if dimensions, _, _ := strings.Cut(strings.Join(strings.Fields(line), " "), " CALLS "); dimensions != tc.cost {
						t.Fatalf("unexpected cost columns: %q", line)
					}
				}
				if !strings.HasSuffix(line, "EST. SAVINGS") {
					continue
				}
				recommendationHeaders++
				if got := strings.Join(strings.Fields(line), " "); got != tc.recs+" ACTION EST. SAVINGS" {
					t.Fatalf("unexpected recommendation columns: %q", line)
				}
				for _, name := range strings.Fields(tc.cost) {
					if strings.Index(costHeader, name) != strings.Index(line, name) {
						t.Errorf("%s is not aligned with the cost table:\n%s\n%s", name, costHeader, line)
					}
				}
			}
			if recommendationHeaders != 2 {
				t.Fatalf("expected both recommendation tiers, got:\n%s", output.String())
			}
		})
	}

	// Hand-built reports can omit RuleCode and continue to render cleanly.
	rep.Recommendations = append(rep.Recommendations, recommend.Recommendation{
		Tier:   1,
		RuleID: recommend.RuleExcessiveRetries,
		Title:  "Manual recommendation",
		Detail: "Manual detail",
	})
	buf.Reset()
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(table) with empty rule code error: %v", err)
	}
	if !strings.Contains(buf.String(), "Manual recommendation") || strings.Contains(buf.String(), "[] Manual recommendation") {
		t.Fatalf("expected clean fallback without empty brackets for empty RuleCode:\n%s", buf.String())
	}
}

func TestWriteTable_ModelAndAgentModelHeaders(t *testing.T) {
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
	if err := Write(&bufFM, sampleReport(analyze.GroupByAgentModel, 0, false), FormatTable); err != nil {
		t.Fatalf("Write(agent,model) error: %v", err)
	}
	fmOut := bufFM.String()
	for _, h := range []string{"AGENT", "MODEL", "PROVIDER"} {
		if !strings.Contains(fmOut, h) {
			t.Fatalf("agent,model table missing %q:\n%s", h, fmOut)
		}
	}
}

func TestWriteTable_EmptyReport(t *testing.T) {
	var buf bytes.Buffer
	rep := analyze.Run("empty.jsonl", nil, 1, analyze.GroupByAgent)
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(empty) error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "No valid usage events found in empty.jsonl.") {
		t.Fatalf("unexpected empty table output:\n%s", out)
	}
	if !strings.Contains(out, "Skipped: 1 invalid record") {
		t.Fatalf("expected singular skipped message:\n%s", out)
	}
}

func TestWriteJSON(t *testing.T) {
	var buf bytes.Buffer
	rep := sampleReport(analyze.GroupByAgent, 1, true)
	rep.Recommendations = []recommend.Recommendation{{
		Tier:     1,
		RuleCode: recommend.CodeLosslessUpgrade,
		RuleID:   recommend.RuleLosslessUpgrade,
		Title:    "Lossless replacement",
		Detail:   "Check the replacement model",
	}}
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
	if decoded.Intel == nil || decoded.Intel.Source != "embedded" || decoded.Intel.PackVersion != intel.Embedded().PackVersion {
		t.Fatalf("unexpected intel metadata in json: %+v", decoded.Intel)
	}
	if decoded.Recommendations == nil {
		t.Fatalf("expected non-nil recommendations slice in json")
	}
	if !strings.Contains(buf.String(), `"rule_code": "ASH101"`) || !strings.Contains(buf.String(), `"rule_id": "lossless_upgrade"`) {
		t.Fatalf("JSON must preserve both rule_code and rule_id:\n%s", buf.String())
	}
}

func TestParseFormat_Focus(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Format
	}{
		{"table", FormatTable},
		{"json", FormatJSON},
		{"focus", FormatFocus},
	} {
		got, err := ParseFormat(tc.in)
		if err != nil {
			t.Fatalf("ParseFormat(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseFormat(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if _, err := ParseFormat("xml"); err == nil {
		t.Fatalf("expected error for unsupported format")
	}

	var buf bytes.Buffer
	rep := sampleReport(analyze.GroupByAgent, 0, false)
	if err := Write(&buf, rep, FormatFocus); err == nil {
		t.Fatalf("expected render.Write to reject FormatFocus (requires event-level input)")
	}
}

func TestWriteTable_RecommendationSavingsPctUsesTotalBill(t *testing.T) {
	totalCost := 100.00
	savingsUSD := 25.00
	modelPct := 50.0
	rep := sampleReport(analyze.GroupByAgent, 0, false)
	rep.Totals.EstCostUSD = &totalCost
	rep.Recommendations = []recommend.Recommendation{
		{
			Tier:          1,
			RuleCode:      "ASH101",
			RuleID:        recommend.RuleLosslessUpgrade,
			Scope:         "refund-reply / gpt-4.1",
			Title:         "Switch gpt-4.1 → gpt-4.2 (lossless upgrade)",
			EstSavingsUSD: &savingsUSD,
			EstSavingsPct: &modelPct,
		},
	}

	var buf bytes.Buffer
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(table) error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "-$25.00 (-25.0%)") {
		t.Fatalf("expected savings formatted as negative amount and percent of total bill, got:\n%s", out)
	}
	if strings.Contains(out, "(50.0%)") {
		t.Fatalf("expected model-level percentage (50.0%%) not to be rendered in table:\n%s", out)
	}
}

func TestWriteTable_NonASCIIAgentAlignment(t *testing.T) {
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	events := []event.Event{
		{
			EventID:       "zh1",
			TS:            ts,
			AppID:         "bot",
			Provider:      "openai",
			Model:         "gpt-4.1-mini",
			TokensIn:      1000,
			TokensOut:     200,
			Agent:         strPtr("客服退款助手"),
			OutcomeStatus: strPtr("success"),
		},
	}
	rep := analyze.Run("events.jsonl", events, 0, analyze.GroupByAgent)
	var buf bytes.Buffer
	if err := Write(&buf, rep, FormatTable); err != nil {
		t.Fatalf("Write(table) error: %v", err)
	}
	lines := strings.Split(buf.String(), "\n")
	var headerLen, sepLen int
	for _, line := range lines {
		if strings.HasPrefix(line, "AGENT") {
			headerLen = len([]rune(line))
		}
		if strings.HasPrefix(line, "---") && sepLen == 0 {
			sepLen = len([]rune(line))
		}
	}
	if headerLen == 0 || sepLen != headerLen {
		t.Fatalf("expected separator rune length (%d) to match header rune length (%d):\n%s", sepLen, headerLen, buf.String())
	}
}
