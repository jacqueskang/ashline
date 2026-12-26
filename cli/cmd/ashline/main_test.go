package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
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
	validPath := filepath.Join("..", "..", "..", "schema", "examples", "valid.jsonl")
	invalidPath := filepath.Join("..", "..", "..", "schema", "examples", "invalid.jsonl")

	// valid.jsonl with table format, path before flags.
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", validPath, "--by", "feature", "--format", "table", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze valid.jsonl exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "(unattributed)") || !strings.Contains(stdout.String(), "rag-answer") {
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

	// invalid.jsonl -> 0 valid, 5 skipped, exit 0.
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
	if badRep.Totals.Calls != 0 || badRep.SkippedLines != 5 {
		t.Fatalf("expected 0 calls and 5 skipped, got %+v", badRep)
	}
}

func TestCLI_StdinAndEmptyInput(t *testing.T) {
	line := `{"schema_version":"1","event_id":"s1","ts":"2026-12-23T15:30:00Z","app_id":"pipe","provider":"openai","model":"gpt-4.1-mini","tokens_in":1000,"tokens_out":500,"tokens_cached":200,"feature":"chat"}` + "\n"
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", "-", "--by", "feature,model", "--format", "table", "--offline"}, strings.NewReader(line), &stdout, &stderr)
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
		{"analyze", "--unknown"},
		{"analyze", "--by", "invalid"},
		{"analyze", "--format", "xml"},
		{"analyze", "--color", "invalid"},
		{"analyze", "--color"},
		{"analyze", "--by"},
		{"analyze", "--intel"},
		{"analyze", "--intel-url"},
		{"analyze", "--until"},
		{"analyze", "--exclude-providers", ",openrouter"},
		{"analyze", "--exclude-providers", "openrouter,,together"},
		{"analyze", "--exclude-providers", "openrouter, openrouter"},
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
		input.WriteString(fmt.Sprintf(`{"schema_version":"1","event_id":"x-%d","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"openai","model":"current","tokens_in":1000000,"tokens_out":100000,"feature":"api"}`+"\n", i))
	}

	runJSON := func(extra ...string) analyze.Report {
		t.Helper()
		args := []string{"analyze", "-", "--intel", intelPath, "--offline", "--format", "json"}
		args = append(args, extra...)
		var stdout, stderr bytes.Buffer
		if code := run(args, strings.NewReader(input.String()), &stdout, &stderr); code != 0 {
			t.Fatalf("CLI exit %d: %s", code, stderr.String())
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
	cloudReport := runJSON("--stay-in-cloud")
	if !hasRecommendationTarget(cloudReport, "vertex") {
		t.Fatalf("--stay-in-cloud should route only to vertex candidate: %+v", cloudReport.Recommendations)
	}
	excludedReport := runJSON("--exclude-providers", " together ")
	if !hasRecommendationTarget(excludedReport, "vertex") {
		t.Fatalf("--exclude-providers should remove together candidate: %+v", excludedReport.Recommendations)
	}
	if !strings.Contains(usageText, "--exclude-providers") || !strings.Contains(usageText, "--stay-in-cloud") {
		t.Fatal("usage must document both provider filter flags")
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
	validPath := filepath.Join("..", "..", "..", "schema", "examples", "valid.jsonl")
	intelPath := filepath.Join("..", "..", "..", "docs", "intel", "v1", "models.json")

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

	// --intel-url + --refresh-intel against httptest.Server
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
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "--intel-url", srv.URL, "--refresh-intel", validPath, "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("--intel-url --refresh-intel exit=%d stderr=%s", code, stderr.String())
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
	code = run([]string{"analyze", "--intel-url", srv.URL, "--format", "json", validPath}, nil, &stdout, &stderr)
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
	validPath := filepath.Join("..", "..", "..", "schema", "examples", "valid.jsonl")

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
	if len(records) != 4 {
		t.Fatalf("expected header + 3 rollup rows for valid.jsonl, got %d", len(records))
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
	if stderr.Len() != 0 {
		t.Fatalf("expected empty stderr on empty focus export, got %q", stderr.String())
	}
	emptyRecords, err := csv.NewReader(&stdout).ReadAll()
	if err != nil {
		t.Fatalf("invalid empty focus CSV: %v", err)
	}
	if len(emptyRecords) != 1 || !reflect.DeepEqual(emptyRecords[0], focus.Header) {
		t.Fatalf("expected header-only CSV for empty stdin, got %v", emptyRecords)
	}
}
