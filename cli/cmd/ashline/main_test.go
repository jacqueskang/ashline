package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/focus"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func TestCLI_VersionAndHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("version exit code %d, want 0", code)
	}
	if !strings.HasPrefix(stdout.String(), "ashline ") {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--help"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("--help exit code %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "ashline analyze") {
		t.Fatalf("help output missing analyze usage: %q", stdout.String())
	}
}

func TestCLI_AnalyzeFixturesAndFlags(t *testing.T) {
	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	validPath := writeFile(t, t.TempDir(), "valid-otlp.jsonl",
		makeEventLine("s1", "2026-12-23T15:30:00Z", "rag-answer")+
			makeEventLine("s2", "2026-12-23T15:31:00Z", "")+
			makeEventLine("s3", "2026-12-23T15:32:00Z", "support"))
	missingUsage := strings.ReplaceAll(
		makeEventLine("bad", "2026-12-23T15:30:00Z", "rag-answer"),
		"gen_ai.usage.output_tokens", "other.output")
	invalidPath := writeFile(t, t.TempDir(), "invalid-otlp.jsonl", missingUsage+
		`{"resourceSpans":true}`+"\n"+`{"event_id":"old","tokens_in":1,"tokens_out":1}`+"\n")

	// valid.jsonl with table format, path before flags.
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", validPath, "--by", "agent", "--format", "table", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze valid.jsonl exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "(unnamed)") || !strings.Contains(stdout.String(), "rag-answer") {
		t.Fatalf("unexpected table output:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "Intel: "+intel.Embedded().PackVersion+" (embedded)") {
		t.Fatalf("expected Intel header in table output:\n%s", stdout.String())
	}

	// valid.jsonl with flags before path and json format.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "--offline", "--by", "model", "--format", "json", validPath}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze json exit=%d stderr=%s", code, stderr.String())
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if rep.Totals.Calls != 3 || rep.SkippedLines != 0 || rep.GroupBy != analyze.GroupByModel {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Missing usage and invalid OTLP are skipped, and legacy JSONL is ignored.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", invalidPath, "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze invalid.jsonl exit=%d stderr=%s", code, stderr.String())
	}
	var badRep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &badRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if badRep.Totals.Calls != 0 || badRep.SkippedLines != 2 || badRep.IgnoredLines != 1 ||
		!strings.Contains(stderr.String(), "missing input or output token counts") {
		t.Fatalf("expected 0 calls, 2 skipped and 1 ignored, got %+v stderr=%q", badRep, stderr.String())
	}
}

func TestCLI_StdinAndEmptyInput(t *testing.T) {
	line := makeRichTraceLine("s1", "2026-12-23T15:30:00Z", "pipe", "test", "chat")
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", "-", "--by", "agent,model", "--format", "table", "--offline"}, strings.NewReader(line), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("stdin exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Source: stdin") || !strings.Contains(stdout.String(), "gpt-4.1-mini") {
		t.Fatalf("unexpected stdin table output:\n%s", stdout.String())
	}

	// Empty stdin returns exit code 0 with friendly message.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "-", "--offline"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("empty stdin exit=%d want 0 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "No valid usage events found in stdin.") {
		t.Fatalf("unexpected empty output:\n%s", stdout.String())
	}

	// --color always placed after `-` must be accepted and emit ANSI escape codes.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "-", "--color", "always", "--offline"}, strings.NewReader(line), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("stdin --color always exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "\x1b[") {
		t.Fatalf("expected ANSI escape sequences with --color always:\n%q", stdout.String())
	}
}

func TestCLI_ExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer

	// Missing file -> exit 1.
	code := run([]string{"analyze", "--offline", "/nonexistent/ashline-missing-file.jsonl"}, nil, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("missing file exit=%d, want 1", code)
	}

	// Invalid flag -> exit 2.
	for _, badArgs := range [][]string{
		{},
		{"bogus"},
		{"analyze", "-", "--unknown"},
		{"analyze", "-", "--otel-genai"},
		{"analyze", "-", "--otel-feature-attr", "gen_ai.agent.name"},
		{"analyze", "-", "--by", "feature"},
		{"analyze", "-", "--by", "team"},
		{"analyze", "-", "--by", "invalid"},
		{"analyze", "-", "--format", "xml"},
		{"analyze", "-", "--color", "invalid"},
		{"analyze", "--color"},
		{"analyze", "--by"},
		{"analyze", "--intel"},
		{"analyze", "-", "--ignore", "ASH999"},
		{"analyze", "--until"},
		{"analyze", "-", "--exclude-providers", ",openrouter"},
		{"analyze", "-", "--exclude-providers", "openrouter,,together"},
		{"analyze", "-", "--exclude-providers", "openrouter, openrouter"},
	} {
		stdout.Reset()
		stderr.Reset()
		if got := run(badArgs, nil, &stdout, &stderr); got != 2 {
			t.Errorf("run(%v) exit=%d, want 2 (stderr=%q)", badArgs, got, stderr.String())
		}
	}
}

func TestCLI_CrossProviderRecommendationFlags(t *testing.T) {
	pack := `{"schema_version":"1","pack_version":"test","generated_at":"2026-12-26T00:00:00Z","currency":"USD","models":{"openai/current":{"provider":"openai","tier":"mid","input_per_1m":10,"output_per_1m":20,"canonical_model":"same"},"together/alternative":{"provider":"together","tier":"mid","input_per_1m":0.1,"output_per_1m":0.2,"canonical_model":"same"},"vertex/alternative":{"provider":"vertex","tier":"mid","input_per_1m":0.2,"output_per_1m":0.4,"canonical_model":"same"}}}`
	intelPath := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(intelPath, []byte(pack), 0o600); err != nil {
		t.Fatal(err)
	}
	var input strings.Builder
	for i := 0; i < 10; i++ {
		input.WriteString(makeTraceLine(fmt.Sprintf("s%d", i), "2026-12-23T15:30:00Z", "app", "test", "api", "current", 1000000, 100000))
	}

	runJSON := func(extra ...string) analyze.Report {
		t.Helper()
		args := []string{"analyze", "-", "--intel", intelPath, "--offline", "--format", "json"}
		args = append(args, extra...)
		var stdout, stderr bytes.Buffer
		if code := run(args, strings.NewReader(input.String()), &stdout, &stderr); code != 0 {
			t.Fatalf("CLI exit %d: %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), `"rule_code": "ASH203"`) || !strings.Contains(stdout.String(), `"rule_id": "cross_provider_switch"`) {
			t.Fatalf("JSON must contain rule_code and rule_id:\n%s", stdout.String())
		}
		var report analyze.Report
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}

	defaultReport := runJSON()
	if len(defaultReport.Recommendations) == 0 || defaultReport.Recommendations[0].RuleID != "cross_provider_switch" {
		t.Fatalf("expected default cross-provider recommendation: %+v (skipped=%d, calls=%d)", defaultReport.Recommendations, defaultReport.SkippedLines, defaultReport.Totals.Calls)
	}
	if defaultReport.Recommendations[0].RuleCode != "ASH203" {
		t.Fatalf("expected cross-provider rule code ASH203, got %+v", defaultReport.Recommendations[0])
	}
	for _, ignoredRule := range []string{"ASH203", "cross_provider_switch"} {
		var stdout, stderr bytes.Buffer
		args := []string{"analyze", "-", "--intel", intelPath, "--offline", "--format", "json", "--ignore", ignoredRule}
		if code := run(args, strings.NewReader(input.String()), &stdout, &stderr); code != 0 {
			t.Fatalf("--ignore %s exit %d: %s", ignoredRule, code, stderr.String())
		}
		var ignoredReport analyze.Report
		if err := json.Unmarshal(stdout.Bytes(), &ignoredReport); err != nil {
			t.Fatalf("invalid JSON with --ignore %s: %v", ignoredRule, err)
		}
		for _, rec := range ignoredReport.Recommendations {
			if rec.RuleID == "cross_provider_switch" {
				t.Errorf("--ignore %s left matching recommendation: %+v", ignoredRule, rec)
			}
		}
		if ignoredReport.Totals.Calls != 10 {
			t.Errorf("--ignore %s changed analyzed call total to %d", ignoredRule, ignoredReport.Totals.Calls)
		}
	}
	var tableOut, tableErr bytes.Buffer
	if code := run([]string{"analyze", "-", "--intel", intelPath, "--offline", "--format", "table"}, strings.NewReader(input.String()), &tableOut, &tableErr); code != 0 {
		t.Fatalf("CLI table exit %d: %s", code, tableErr.String())
	}
	if !strings.Contains(tableOut.String(), "Tier 2 recommendations (verify quality first)") || !strings.Contains(tableOut.String(), "[ASH203] Consider moving") {
		t.Fatalf("terminal output missing cross-provider rule code:\n%s", tableOut.String())
	}
	excludedReport := runJSON("--exclude-providers", " together ")
	if !hasRecommendationTarget(excludedReport, "vertex") {
		t.Fatalf("--exclude-providers should remove together candidate: %+v", excludedReport.Recommendations)
	}
	if !strings.Contains(usageText, "--exclude-providers") || !strings.Contains(usageText, "--ignore") {
		t.Fatal("usage must document provider and rule filter flags")
	}
}

func TestCLI_IgnoreUnknownRule(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"analyze", "-", "--ignore", "ASH999"}, nil, &stdout, &stderr); code != 2 {
		t.Fatalf("unknown --ignore rule exit=%d, want 2 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), `--ignore contains unknown rule "ASH999"`) {
		t.Fatalf("unknown --ignore rule should have a clear error, got %q", stderr.String())
	}
}

func hasRecommendationTarget(report analyze.Report, provider string) bool {
	for _, rec := range report.Recommendations {
		if rec.RuleID == "cross_provider_switch" && strings.Contains(rec.Title, provider) {
			return true
		}
	}
	return false
}

func TestCLI_IntelFlags(t *testing.T) {
	validPath := filepath.Join("..", "..", "..", "examples", "genai-otlp.jsonl")
	intelPath := filepath.Join("..", "..", "internal", "intel", "snapshot.v1.json")

	// --intel <file>
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", "--intel", intelPath, "--format", "json", validPath}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("--intel exit=%d stderr=%s", code, stderr.String())
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if rep.Intel == nil || rep.Intel.Source != intel.SourceFile {
		t.Fatalf("expected intel source=file, got %+v", rep.Intel)
	}

	// --intel missing file -> exit 1
	stdout.Reset()
	stderr.Reset()
	if got := run([]string{"analyze", "--intel", "/nonexistent/intel.json", validPath}, nil, &stdout, &stderr); got != 1 {
		t.Fatalf("missing --intel exit=%d, want 1", got)
	}

	// ASHLINE_INTEL_URL + --refresh-intel against httptest.Server
	var hits atomic.Int32
	rawIntel, err := os.ReadFile(intelPath)
	if err != nil {
		t.Fatalf("read intel fixture: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("ETag", `"cli-test"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawIntel)
	}))
	defer srv.Close()

	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	t.Setenv("ASHLINE_INTEL_URL", srv.URL)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "--refresh-intel", validPath, "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ASHLINE_INTEL_URL --refresh-intel exit=%d stderr=%s", code, stderr.String())
	}
	var pulledRep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &pulledRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if pulledRep.Intel == nil || pulledRep.Intel.Source != intel.SourcePulled || hits.Load() != 1 {
		t.Fatalf("expected pulled intel with 1 hit, got intel=%+v hits=%d", pulledRep.Intel, hits.Load())
	}

	// Subsequent run without --refresh-intel uses cache (still 1 hit total).
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "--format", "json", validPath}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("cached run exit=%d stderr=%s", code, stderr.String())
	}
	var cachedRep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &cachedRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if cachedRep.Intel == nil || cachedRep.Intel.Source != intel.SourceCached || hits.Load() != 1 {
		t.Fatalf("expected cached intel with 1 total hit, got intel=%+v hits=%d", cachedRep.Intel, hits.Load())
	}
}

func TestCLI_AnalyzeFocusCSV(t *testing.T) {
	validPath := filepath.Join("..", "..", "..", "examples", "genai-otlp.jsonl")

	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", validPath, "--format", "focus", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze --format focus exit=%d stderr=%s", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected empty stderr on offline focus export, got %q", stderr.String())
	}

	records, err := csv.NewReader(&stdout).ReadAll()
	if err != nil {
		t.Fatalf("invalid focus CSV: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected header + 1 rollup row for sample OTLP export, got %d", len(records))
	}
	if !reflect.DeepEqual(records[0], focus.Header) {
		t.Fatalf("CSV header mismatch:\n got: %v\nwant: %v", records[0], focus.Header)
	}

	// Empty stdin with --format focus outputs header row and exits 0.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "-", "--format", "focus", "--offline"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("empty focus stdin exit=%d want 0 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no matching GenAI inference spans") {
		t.Fatalf("expected no-span diagnostic, got %q", stderr.String())
	}
	emptyRecords, err := csv.NewReader(&stdout).ReadAll()
	if err != nil {
		t.Fatalf("invalid empty focus CSV: %v", err)
	}
	if len(emptyRecords) != 1 || !reflect.DeepEqual(emptyRecords[0], focus.Header) {
		t.Fatalf("expected header-only CSV for empty stdin, got %v", emptyRecords)
	}
}

func TestCLI_PricesOfficialInstrumentorExports(t *testing.T) {
	pack := `{"schema_version":"1","pack_version":"fixture","generated_at":"2026-12-30T00:00:00Z","currency":"USD","models":{"gpt-4.1":{"provider":"openai","tier":"mid","input_per_1m":2,"output_per_1m":8,"cached_input_per_1m":0.5},"claude-sonnet-4-5":{"provider":"anthropic","tier":"mid","input_per_1m":3,"output_per_1m":15,"cached_input_per_1m":0.3,"cache_write_per_1m":3.75}}}`
	intelPath := writeFile(t, t.TempDir(), "models.json", pack)
	for _, tt := range []struct {
		file, model, agent          string
		tokensIn, tokensOut, cached int64
		cost                        float64
	}{
		{"openai-otlp.jsonl", "gpt-4.1", "support-chat", 1200, 160, 400, 0.00308},
		{"anthropic-otlp.jsonl", "claude-sonnet-4-5", "refund-review", 2100, 160, 100, 0.00903},
	} {
		t.Run(tt.file, func(t *testing.T) {
			input := filepath.Join("..", "..", "..", "examples", tt.file)
			var stdout, stderr bytes.Buffer
			code := run([]string{"analyze", input, "--intel", intelPath, "--by", "app_id,agent,model", "--format", "json"}, nil, &stdout, &stderr)
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("exit=%d stderr=%q", code, stderr.String())
			}
			var rep analyze.Report
			if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
				t.Fatal(err)
			}
			if rep.Totals.Calls != 1 || rep.Totals.PricedCalls != 1 || len(rep.Rows) != 1 {
				t.Fatalf("unexpected report: %+v", rep)
			}
			got := rep.Rows[0]
			if got.AppID != "support-api" || got.Agent != tt.agent || got.Model != tt.model ||
				got.TokensIn != tt.tokensIn || got.TokensOut != tt.tokensOut || got.TokensCached != tt.cached ||
				got.EstCostUSD == nil || math.Abs(*got.EstCostUSD-tt.cost) > 1e-9 {
				t.Fatalf("unexpected attribution: %+v, want %+v", got, tt)
			}
		})
	}
}

func TestCLI_StandardAndLegacyCacheWritePriceMatch(t *testing.T) {
	original, err := os.ReadFile(filepath.Join("..", "..", "..", "examples", "anthropic-otlp.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	legacy := bytes.ReplaceAll(original, []byte("gen_ai.usage.cache_write.input_tokens"), []byte("gen_ai.usage.cache_creation.input_tokens"))
	if bytes.Equal(legacy, original) {
		t.Fatal("fixture has no standard cache-write attribute")
	}
	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	singleCost := func(input []byte) float64 {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := run([]string{"analyze", "-", "--offline", "--format", "json"}, bytes.NewReader(input), &stdout, &stderr); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, stderr.String())
		}
		var rep analyze.Report
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if rep.Totals.PricedCalls != 1 || rep.Totals.EstCostUSD == nil {
			t.Fatalf("expected one priced call, got %+v", rep.Totals)
		}
		return *rep.Totals.EstCostUSD
	}
	if got, want := singleCost(legacy), singleCost(original); got != want {
		t.Fatalf("estimated cost disagrees between old and new usages: %v != %v", got, want)
	}
}
