package main

import (
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
)

func gzipBytes(t *testing.T, data string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write([]byte(data)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func makeRichEventLine(id, ts, appID, team, env, feature string) string {
	return `{"schema_version":"1","event_id":"` + id +
		`","ts":"` + ts +
		`","app_id":"` + appID +
		`","provider":"openai","model":"gpt-4.1-mini","tokens_in":1000,"tokens_out":200` +
		`,"team":"` + team + `","env":"` + env + `","feature":"` + feature + `"}` + "\n"
}

func writeBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestCLI_RecursiveArchiveGzipEnvelopesAndMultiPath(t *testing.T) {
	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	root := t.TempDir()
	extraFile := filepath.Join(t.TempDir(), "single.jsonl")

	// Nested plain file with K8s CRI prefix + business noise.
	cri := "2026-12-20T10:00:00Z INFO healthcheck ok\n" +
		"2026-12-20T10:01:00Z stdout F " + makeRichEventLine("e1", "2026-12-20T10:01:00Z", "svc-a", "core", "prod", "rag")
	writeBytes(t, filepath.Join(root, "2026", "12", "20", "pod-a.jsonl"), []byte(cri))

	// Nested .jsonl.gz with duplicate e1 and new e2 (Docker wrapper).
	dockerJSON, err := json.Marshal(map[string]string{
		"log": makeRichEventLine("e2", "2026-12-21T09:00:00Z", "svc-b", "growth", "prod", "summary"),
	})
	if err != nil {
		t.Fatalf("marshal docker: %v", err)
	}
	gzContent := makeRichEventLine("e1", "2026-12-20T10:01:00Z", "svc-a", "core", "prod", "rag") + string(dockerJSON) + "\n"
	writeBytes(t, filepath.Join(root, "2026", "12", "21", "pod-b.jsonl.gz"), gzipBytes(t, gzContent))

	// Extensionless Firehose gzip file with concatenated JSON objects.
	fh := strings.TrimSpace(makeRichEventLine("e3", "2026-12-21T23:59:50Z", "svc-a", "core", "staging", "triage")) +
		strings.TrimSpace(makeRichEventLine("e4", "2026-12-22T00:05:00Z", "svc-b", "growth", "prod", "summary"))
	// Cross-midnight event e3 sits in 2026/12/22 folder; e4 is on/after --until 2026-12-22.
	writeBytes(t, filepath.Join(root, "2026", "12", "22", "firehose-batch"), gzipBytes(t, fh))

	// Unrelated file & hidden dir should be ignored.
	writeBytes(t, filepath.Join(root, "README.md"), []byte("ignore me\n"))
	writeBytes(t, filepath.Join(root, ".hidden", "events.jsonl"), []byte(makeRichEventLine("eh", "2026-12-21T01:00:00Z", "h", "h", "h", "h")))

	// Separate positional file with e5 + wrapped zero-payload violation.
	badPrompt := `{"schema_version":"1","event_id":"bad","ts":"2026-12-21T12:00:00Z","app_id":"x","provider":"openai","model":"gpt-4o","tokens_in":1,"tokens_out":1,"prompt":"TOP_SECRET"}` + "\n"
	writeBytes(t, extraFile, []byte(makeRichEventLine("e5", "2026-12-21T12:00:00Z", "svc-a", "core", "prod", "rag")+badPrompt))

	// Run with --since 2026-12-20 --until 2026-12-22:
	// expects e1, e2, e3 (cross-midnight kept!), e5 (4 unique calls); e4 excluded; e1 deduped; bad skipped.
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"analyze", root, extraFile,
		"--since", "2026-12-20",
		"--until", "2026-12-22",
		"--by", "app_id,feature",
		"--format", "json",
		"--offline",
	}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze archive exit=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "TOP_SECRET") || strings.Contains(stderr.String(), "TOP_SECRET") {
		t.Fatalf("zero-payload leak detected!")
	}

	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Totals.Calls != 4 {
		t.Fatalf("expected 4 unique calls in [2026-12-20, 2026-12-22), got %d (rows=%+v)", rep.Totals.Calls, rep.Rows)
	}
	if rep.DuplicatesSkipped != 1 {
		t.Fatalf("expected 1 duplicate skipped, got %d", rep.DuplicatesSkipped)
	}
	if rep.SkippedLines != 1 {
		t.Fatalf("expected 1 skipped violation, got %d", rep.SkippedLines)
	}
	if rep.IgnoredLines != 1 {
		t.Fatalf("expected 1 ignored business line, got %d", rep.IgnoredLines)
	}

	// Verify --no-dedupe counts duplicate e1 twice.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"analyze", root, extraFile,
		"--since", "2026-12-20",
		"--until", "2026-12-22",
		"--no-dedupe",
		"--format", "json",
		"--offline",
	}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze --no-dedupe exit=%d stderr=%s", code, stderr.String())
	}
	rep = analyze.Report{}
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Totals.Calls != 5 || rep.DuplicatesSkipped != 0 {
		t.Fatalf("expected 5 calls and 0 dupes with --no-dedupe, got calls=%d dupes=%d", rep.Totals.Calls, rep.DuplicatesSkipped)
	}

	// Verify table output for --by team,env and duplicates summary line.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", root, "--by", "team,env", "--format", "table", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze table team,env exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"TEAM", "ENV", "core", "growth", "Duplicates skipped: 1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in table output:\n%s", want, out)
		}
	}

	// Verify streaming --format focus also dedupes e1 and excludes bad prompt.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", root, extraFile, "--format", "focus", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze focus exit=%d stderr=%s", code, stderr.String())
	}
	rows, err := csv.NewReader(strings.NewReader(stdout.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse focus csv: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("expected header + data rows in focus csv, got %d", len(rows))
	}
}

func TestCLI_GzipStdinAndInvalidUntil(t *testing.T) {
	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	gz := gzipBytes(t, makeRichEventLine("s1", "2026-12-23T10:00:00Z", "app", "core", "prod", "chat"))

	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", "-", "--format", "json", "--offline"}, bytes.NewReader(gz), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("gzip stdin exit=%d stderr=%s", code, stderr.String())
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Totals.Calls != 1 {
		t.Fatalf("expected 1 call from gzip stdin, got %d", rep.Totals.Calls)
	}

	// --until <= --since -> exit 2.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "-", "--since", "2026-12-23", "--until", "2026-12-22", "--offline"}, bytes.NewReader(nil), &stdout, &stderr)
	if code != 2 {
		t.Fatalf("expected exit 2 when --until <= --since, got %d (stderr=%s)", code, stderr.String())
	}
}

func TestCLI_StreamingEquivalenceOnDemo(t *testing.T) {
	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	demoPath := filepath.Join("..", "..", "..", "examples", "demo.jsonl")
	f, err := os.Open(demoPath)
	if err != nil {
		t.Fatalf("open demo.jsonl: %v", err)
	}
	defer f.Close()
	parsed, err := event.ParseJSONL(f)
	if err != nil {
		t.Fatalf("ParseJSONL demo: %v", err)
	}
	want := analyze.Run(demoPath, parsed.Events, parsed.SkippedLines, analyze.GroupByFeature)

	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", demoPath, "--by", "feature", "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze demo exit=%d stderr=%s", code, stderr.String())
	}
	var got analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode demo json: %v", err)
	}
	if got.Totals.Calls != want.Totals.Calls ||
		got.Totals.TokensIn != want.Totals.TokensIn ||
		got.Totals.TokensOut != want.Totals.TokensOut ||
		got.Totals.TokensCached != want.Totals.TokensCached ||
		got.Totals.PricedCalls != want.Totals.PricedCalls ||
		got.Totals.UnpricedCalls != want.Totals.UnpricedCalls ||
		got.Totals.Errors != want.Totals.Errors ||
		got.Totals.Timeouts != want.Totals.Timeouts ||
		got.Totals.Cancelled != want.Totals.Cancelled ||
		got.Totals.EstCostUSD == nil || want.Totals.EstCostUSD == nil ||
		*got.Totals.EstCostUSD != *want.Totals.EstCostUSD ||
		len(got.Recommendations) != len(want.Recommendations) {
		t.Fatalf("streaming mismatch:\ngot=%+v\nwant=%+v", got.Totals, want.Totals)
	}
}

func TestCLI_OTLPGzipArchiveAndCrossFormatDedupe(t *testing.T) {
	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	dir := t.TempDir()

	// Regular JSONL file containing shared-1.
	writeBytes(t, filepath.Join(dir, "events.jsonl"), []byte(makeRichEventLine("shared-1", "2026-12-23T10:00:00Z", "svc-a", "core", "prod", "rag")))

	// Gzipped OTLP NDJSON containing duplicate shared-1, new otlp-2, and a third-party GenAI span (ignored).
	otlpLine := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"svc-b"}}]},"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"t1","spanId":"1","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"ashline.marker","value":{"stringValue":"event.v1"}},{"key":"ashline.event_id","value":{"stringValue":"shared-1"}},{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4.1-mini"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":1000}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":200}},{"key":"ashline.feature","value":{"stringValue":"rag"}}]},{"traceId":"t2","spanId":"2","endTimeUnixNano":"1766484060000000000","attributes":[{"key":"ashline.marker","value":{"stringValue":"event.v1"}},{"key":"ashline.event_id","value":{"stringValue":"otlp-2"}},{"key":"gen_ai.provider.name","value":{"stringValue":"anthropic"}},{"key":"gen_ai.response.model","value":{"stringValue":"claude-sonnet-4-5"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":2000}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":400}},{"key":"ashline.feature","value":{"stringValue":"summary"}}]}]},{"scope":{"name":"openllmetry"},"spans":[{"traceId":"t3","spanId":"3","attributes":[{"key":"gen_ai.system","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":9999}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":9999}}]}]}]}]}` + "\n"
	writeBytes(t, filepath.Join(dir, "otel-export.json.gz"), gzipBytes(t, otlpLine))

	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", dir, "--by", "app_id,feature", "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze mixed otlp exit=%d stderr=%s", code, stderr.String())
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Totals.Calls != 2 || rep.DuplicatesSkipped != 1 || rep.SkippedLines != 0 || rep.IgnoredLines != 1 {
		t.Fatalf("unexpected mixed otlp report: calls=%d dupes=%d skipped=%d ignored=%d",
			rep.Totals.Calls, rep.DuplicatesSkipped, rep.SkippedLines, rep.IgnoredLines)
	}

	// Verify FOCUS 1.5 CSV export also succeeds cleanly over mixed JSONL + OTLP.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--format", "focus", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze mixed otlp focus exit=%d stderr=%s", code, stderr.String())
	}
	rows, err := csv.NewReader(strings.NewReader(stdout.String())).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("expected header + 2 focus rows, got len=%d err=%v", len(rows), err)
	}
}

func TestAnalyze_OtelGenAIZeroSDK(t *testing.T) {
	dir := t.TempDir()
	// Third-party OpenLLMetry OTLP export (no Ashline SDK markers) with a parent workflow span and a prompt payload.
	var spans []string
	// Parent workflow span without tokens (must be ignored).
	spans = append(spans, `{"traceId":"parent","spanId":"p0","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.operation.name","value":{"stringValue":"workflow"}},{"key":"gen_ai.system","value":{"stringValue":"openai"}},{"key":"gen_ai.request.model","value":{"stringValue":"gpt-4o"}}]}`)
	// 12 calls on gpt-4o (legacy OpenLLMetry fields + custom feature attribute + prompt payload).
	for i := 0; i < 12; i++ {
		spans = append(spans, fmt.Sprintf(`{"traceId":"t%d","spanId":"s%d","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.system","value":{"stringValue":"openai"}},{"key":"gen_ai.request.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.prompt_tokens","value":{"intValue":2000}},{"key":"gen_ai.usage.completion_tokens","value":{"intValue":200}},{"key":"gen_ai.prompt","value":{"stringValue":"NEVER_LEAK_ME"}},{"key":"app.feature","value":{"stringValue":"ticket-triage"}}]}`, i, i))
	}
	otlpLine := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"support-api"}}]},"scopeSpans":[{"scope":{"name":"openllmetry"},"spans":[` + strings.Join(spans, ",") + `]}]}]}` + "\n"
	writeBytes(t, filepath.Join(dir, "openllmetry.json.gz"), gzipBytes(t, otlpLine))

	// Default mode ignores third-party spans completely.
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", dir, "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("default analyze exit=%d stderr=%s", code, stderr.String())
	}
	var defaultRep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &defaultRep); err != nil {
		t.Fatalf("decode default json: %v", err)
	}
	if defaultRep.Totals.Calls != 0 || defaultRep.IgnoredLines != 13 {
		t.Fatalf("default mode expected 0 calls / 13 ignored, got calls=%d ignored=%d", defaultRep.Totals.Calls, defaultRep.IgnoredLines)
	}

	// --otel-genai parses all 12 LLM spans, ignores the parent workflow span, never leaks prompts, and triggers ASH101.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--otel-genai", "--feature-attr", "app.feature", "--by", "feature,model", "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("otel-genai analyze exit=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "NEVER_LEAK_ME") || strings.Contains(stderr.String(), "NEVER_LEAK_ME") {
		t.Fatalf("prompt payload leaked in output!")
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Totals.Calls != 12 || rep.IgnoredLines != 1 || rep.SkippedLines != 0 {
		t.Fatalf("unexpected otel-genai report: calls=%d ignored=%d skipped=%d", rep.Totals.Calls, rep.IgnoredLines, rep.SkippedLines)
	}
	if len(rep.Rows) != 1 || rep.Rows[0].Feature != "ticket-triage" || rep.Rows[0].Model != "gpt-4o" {
		t.Fatalf("unexpected rows: %+v", rep.Rows)
	}
	foundASH101 := false
	for _, r := range rep.Recommendations {
		if r.RuleCode == "ASH101" {
			foundASH101 = true
			break
		}
	}
	if !foundASH101 {
		t.Fatalf("expected ASH101 recommendation for gpt-4o, got: %+v", rep.Recommendations)
	}

	// FOCUS 1.5 export also works with --otel-genai.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--otel-genai", "--feature-attr", "app.feature", "--format", "focus", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("otel-genai focus exit=%d stderr=%s", code, stderr.String())
	}
	rows, err := csv.NewReader(strings.NewReader(stdout.String())).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected header + 1 focus row, got len=%d err=%v", len(rows), err)
	}
}
