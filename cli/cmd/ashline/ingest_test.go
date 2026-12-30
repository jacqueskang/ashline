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
	"time"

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

func makeTraceLine(id, timestamp, appID, env, feature, model string, tokensIn, tokensOut int64, extra ...testAttribute) string {
	ts, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		panic(err)
	}
	attrs := []testAttribute{
		{"gen_ai.operation.name", "stringValue", "chat"},
		{"gen_ai.provider.name", "stringValue", "openai"},
		{"gen_ai.response.model", "stringValue", model},
		{"gen_ai.usage.input_tokens", "intValue", tokensIn},
		{"gen_ai.usage.output_tokens", "intValue", tokensOut},
	}
	if feature != "" {
		attrs = append(attrs, testAttribute{"gen_ai.agent.name", "stringValue", feature})
	}
	span := map[string]any{
		"traceId":         "a218ad69cb3a0ed3b5f04634b45fd001",
		"spanId":          id,
		"endTimeUnixNano": fmt.Sprint(ts.UnixNano()),
		"attributes":      testAttrs(append(attrs, extra...)...),
	}
	resource := map[string]any{
		"resource": map[string]any{"attributes": testAttrs(
			testAttribute{"service.name", "stringValue", appID},
			testAttribute{"deployment.environment.name", "stringValue", env},
		)},
		"scopeSpans": []any{map[string]any{"spans": []any{span}}},
	}
	encoded, err := json.Marshal(map[string]any{"resourceSpans": []any{resource}})
	if err != nil {
		panic(err)
	}
	return string(encoded) + "\n"
}

type testAttribute struct {
	key, kind string
	value     any
}

func testAttrs(attrs ...testAttribute) []any {
	out := make([]any, 0, len(attrs))
	for _, attr := range attrs {
		out = append(out, map[string]any{"key": attr.key, "value": map[string]any{attr.kind: attr.value}})
	}
	return out
}

func makeRichTraceLine(id, ts, appID, env, feature string) string {
	return makeTraceLine(id, ts, appID, env, feature, "gpt-4.1-mini", 1000, 200)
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
		"2026-12-20T10:01:00Z stdout F " + makeRichTraceLine("e1", "2026-12-20T10:01:00Z", "svc-a", "prod", "rag")
	writeBytes(t, filepath.Join(root, "2026", "12", "20", "pod-a.jsonl"), []byte(cri))

	// Nested .jsonl.gz with duplicate e1 and new e2 (Docker wrapper).
	dockerJSON, err := json.Marshal(map[string]string{
		"log": makeRichTraceLine("e2", "2026-12-21T09:00:00Z", "svc-b", "prod", "summary"),
	})
	if err != nil {
		t.Fatalf("marshal docker: %v", err)
	}
	gzContent := makeRichTraceLine("e1", "2026-12-20T10:01:00Z", "svc-a", "prod", "rag") + string(dockerJSON) + "\n"
	writeBytes(t, filepath.Join(root, "2026", "12", "21", "pod-b.jsonl.gz"), gzipBytes(t, gzContent))

	// Extensionless Firehose gzip file with concatenated JSON objects.
	fh := strings.TrimSpace(makeRichTraceLine("e3", "2026-12-21T23:59:50Z", "svc-a", "staging", "triage")) +
		strings.TrimSpace(makeRichTraceLine("e4", "2026-12-22T00:05:00Z", "svc-b", "prod", "summary"))
	// Cross-midnight event e3 sits in 2026/12/22 folder; e4 is on/after --until 2026-12-22.
	writeBytes(t, filepath.Join(root, "2026", "12", "22", "firehose-batch"), gzipBytes(t, fh))

	// Unrelated file & hidden dir should be ignored.
	writeBytes(t, filepath.Join(root, "README.md"), []byte("ignore me\n"))
	writeBytes(t, filepath.Join(root, ".hidden", "events.jsonl"), []byte(makeRichTraceLine("eh", "2026-12-21T01:00:00Z", "h", "h", "h")))

	// A separate file also contains an incomplete inference span with private content.
	badPrompt := makeTraceLine("bad", "2026-12-21T12:00:00Z", "svc-a", "prod", "rag", "gpt-4.1-mini", 1000, 200,
		testAttribute{"gen_ai.usage.output_tokens", "stringValue", "TOP_SECRET"})
	writeBytes(t, extraFile, []byte(makeRichTraceLine("e5", "2026-12-21T12:00:00Z", "svc-a", "prod", "rag")+badPrompt))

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
		t.Fatalf("expected 1 skipped invalid span, got %d", rep.SkippedLines)
	}
	if rep.IgnoredLines != 1 {
		t.Fatalf("expected 1 ignored business line, got %d", rep.IgnoredLines)
	}

	// Verify table output for --by app_id,env and duplicates summary line.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", root, "--by", "app_id,env", "--format", "table", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze table app_id,env exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"APP_ID", "ENV", "svc-a", "svc-b", "Duplicates skipped: 1"} {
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
	gz := gzipBytes(t, makeRichTraceLine("s1", "2026-12-23T10:00:00Z", "app", "prod", "chat"))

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
	demoPath := filepath.Join("..", "..", "..", "examples", "demo-otlp.jsonl")
	f, err := os.Open(demoPath)
	if err != nil {
		t.Fatalf("open demo-otlp.jsonl: %v", err)
	}
	defer f.Close()
	var events []event.Event
	stats, err := event.ScanEvents(f, "", func(ev event.Event) { events = append(events, ev) })
	if err != nil || stats != (event.ScanStats{ValidEvents: 454}) {
		t.Fatalf("scan demo: %+v, %v", stats, err)
	}
	want := analyze.Run(demoPath, events, stats.SkippedLines, analyze.GroupByFeature)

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

	// OTLP inference spans are consumed by default and grouped by service/model.
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", dir, "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("default analyze exit=%d stderr=%s", code, stderr.String())
	}
	var defaultRep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &defaultRep); err != nil {
		t.Fatalf("decode default json: %v", err)
	}
	if defaultRep.Totals.Calls != 12 || defaultRep.IgnoredLines != 1 ||
		defaultRep.GroupBy != analyze.GroupByAppModel || len(defaultRep.Rows) != 1 ||
		defaultRep.Rows[0].AppID != "support-api" {
		t.Fatalf("unexpected default report: %+v", defaultRep)
	}

	// Custom feature mapping preserves totals and does not surface payloads.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--otel-feature-attr", "app.feature", "--by", "feature,model", "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("OTLP analyze exit=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "NEVER_LEAK_ME") || strings.Contains(stderr.String(), "NEVER_LEAK_ME") {
		t.Fatalf("prompt payload leaked in output!")
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Totals.Calls != 12 || rep.IgnoredLines != 1 || rep.SkippedLines != 0 {
		t.Fatalf("unexpected OTLP report: calls=%d ignored=%d skipped=%d", rep.Totals.Calls, rep.IgnoredLines, rep.SkippedLines)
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

	// FOCUS also supports the same feature mapping.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--otel-feature-attr", "app.feature", "--format", "focus", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("OTLP focus exit=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "NEVER_LEAK_ME") || strings.Contains(stderr.String(), "NEVER_LEAK_ME") {
		t.Fatal("prompt payload leaked from FOCUS export")
	}
	rows, err := csv.NewReader(strings.NewReader(stdout.String())).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected header + 1 focus row, got len=%d err=%v", len(rows), err)
	}
}
