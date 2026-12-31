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

func makeTraceLine(id, timestamp, appID, env, agent, model string, tokensIn, tokensOut int64, extra ...testAttribute) string {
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
	if agent != "" {
		attrs = append(attrs, testAttribute{"gen_ai.agent.name", "stringValue", agent})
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

func makeRichTraceLine(id, ts, appID, env, agent string) string {
	return makeTraceLine(id, ts, appID, env, agent, "gpt-4.1-mini", 1000, 200)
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

func TestCLI_RecommendationsFollowAttributionGrouping(t *testing.T) {
	intelPath := filepath.Join(t.TempDir(), "models.json")
	pack := `{"schema_version":"1","pack_version":"test","generated_at":"2026-12-26T00:00:00Z","currency":"USD","models":{"chat-model":{"provider":"openai","tier":"mid","input_per_1m":2,"output_per_1m":8,"supports_batch":true,"batch_discount_pct":50}}}`
	writeBytes(t, intelPath, []byte(pack))
	var input strings.Builder
	for _, app := range []string{"support-api", "refund-api"} {
		for i := range 30 {
			input.WriteString(makeTraceLine(fmt.Sprintf("%s-%d", app, i), "2026-12-23T15:30:00Z", app, "prod", "triage", "chat-model", 10_000, 100, testAttribute{"gen_ai.request.stream", "boolValue", false}))
		}
	}

	for _, tc := range []struct {
		name, by, scope string
		rows            int
	}{
		{name: "default separates services", rows: 2},
		{name: "model explicitly combines services", by: "model", scope: "chat-model", rows: 1},
		{name: "agent explicitly combines services", by: "agent", scope: "triage / chat-model", rows: 1},
		{name: "service and agent separate services", by: "app_id,agent", rows: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"analyze", "-", "--intel", intelPath, "--format", "json"}
			if tc.by != "" {
				args = append(args, "--by", tc.by)
			}
			var stdout, stderr bytes.Buffer
			if code := run(args, strings.NewReader(input.String()), &stdout, &stderr); code != 0 {
				t.Fatalf("CLI exit %d: %s", code, stderr.String())
			}
			var report analyze.Report
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Rows) != tc.rows {
				t.Fatalf("rows = %d, want %d", len(report.Rows), tc.rows)
			}
			for _, rec := range report.Recommendations {
				if rec.RuleCode == "ASH105" {
					if tc.scope == "" || rec.Scope != tc.scope || rec.Provider != "openai" {
						t.Fatalf("unexpected Batch recommendation: %+v", rec)
					}
					return
				}
			}
			if tc.scope != "" {
				t.Fatalf("missing Batch recommendation for %q: %+v", tc.scope, report.Recommendations)
			}
		})
	}
}

func TestCLI_AgentIsOptionalAndUsesOnlyTheStandardAttribute(t *testing.T) {
	t.Setenv("ASHLINE_CACHE_DIR", t.TempDir())
	input := makeRichTraceLine("named", "2026-12-23T15:30:00Z", "support-api", "prod", "triage") +
		makeTraceLine("unnamed", "2026-12-23T15:31:00Z", "support-api", "prod", "", "gpt-4.1-mini", 1000, 200,
			testAttribute{"app.feature", "stringValue", "legacy-label"})

	read := func(extra ...string) analyze.Report {
		t.Helper()
		args := append([]string{"analyze", "-", "--format", "json", "--offline"}, extra...)
		var stdout, stderr bytes.Buffer
		if code := run(args, strings.NewReader(input), &stdout, &stderr); code != 0 {
			t.Fatalf("CLI exit %d: %s", code, stderr.String())
		}
		for _, removed := range []string{`"unattributed"`, `"feature"`, "legacy-label"} {
			if strings.Contains(stdout.String(), removed) {
				t.Fatalf("removed field or attribute %q in report:\n%s", removed, stdout.String())
			}
		}
		var report analyze.Report
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}

	defaultReport := read()
	if len(defaultReport.Rows) != 1 || defaultReport.Rows[0].Agent != "" || defaultReport.Totals.Calls != 2 {
		t.Fatalf("expected service/model grouping for both calls, got %+v", defaultReport)
	}
	agentReport := read("--by", "agent")
	if len(agentReport.Rows) != 2 || agentReport.Rows[0].Agent != analyze.UnnamedAgent ||
		agentReport.Rows[1].Agent != "triage" || agentReport.Totals.Calls != 2 ||
		agentReport.Totals.EstCostUSD == nil || defaultReport.Totals.EstCostUSD == nil ||
		*agentReport.Totals.EstCostUSD != *defaultReport.Totals.EstCostUSD {
		t.Fatalf("expected unnamed and triage buckets without changing estimated costs, got %+v", agentReport)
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
		"--by", "app_id,agent",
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
	stats, err := event.ScanEvents(f, func(ev event.Event) { events = append(events, ev) })
	if err != nil || stats != (event.ScanStats{ValidEvents: 454}) {
		t.Fatalf("scan demo: %+v, %v", stats, err)
	}
	want := analyze.Run(demoPath, events, stats.SkippedLines, analyze.GroupByAgent)

	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", demoPath, "--by", "agent", "--format", "json", "--offline"}, nil, &stdout, &stderr)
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
	// 12 calls on gpt-4o (legacy OpenLLMetry fields + standard Agent name + prompt payload).
	for i := 0; i < 12; i++ {
		spans = append(spans, fmt.Sprintf(`{"traceId":"t%d","spanId":"s%d","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.system","value":{"stringValue":"openai"}},{"key":"gen_ai.request.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.prompt_tokens","value":{"intValue":2000}},{"key":"gen_ai.usage.completion_tokens","value":{"intValue":200}},{"key":"gen_ai.prompt","value":{"stringValue":"NEVER_LEAK_ME"}},{"key":"gen_ai.agent.name","value":{"stringValue":"ticket-triage"}}]}`, i, i))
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

	// Grouping by Agent preserves totals and does not surface payloads.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--by", "agent,model", "--format", "json", "--offline"}, nil, &stdout, &stderr)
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
	if len(rep.Rows) != 1 || rep.Rows[0].Agent != "ticket-triage" || rep.Rows[0].Model != "gpt-4o" {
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

	// FOCUS exports the same Agent label as a conditional tag.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--format", "focus", "--offline"}, nil, &stdout, &stderr)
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
	if tags := rows[1][13]; tags != `{"app_id":"support-api","agent":"ticket-triage"}` {
		t.Fatalf("unexpected FOCUS tags: %s", tags)
	}
}

func TestCLI_InheritsGenAIMetadataAcrossRotatedFiles(t *testing.T) {
	dir := t.TempDir()
	batch := func(span string) string {
		return `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"example-sdk"}}]},"scopeSpans":[{"spans":[{"traceId":"test-trace","endTimeUnixNano":"1798632000400000000",` + span + `}]}]}]}` + "\n"
	}
	writeRequestArchive := func(attrs ...testAttribute) {
		t.Helper()
		encodedAttrs, err := json.Marshal(testAttrs(attrs...))
		if err != nil {
			t.Fatal(err)
		}
		writeBytes(t, filepath.Join(dir, "traces-2026-12-29-size.jsonl.gz"), gzipBytes(t,
			batch(`"spanId":"stream","parentSpanId":"request"`)+
				batch(`"spanId":"request","attributes":`+string(encodedAttrs))))
	}
	writeBytes(t, filepath.Join(dir, "traces.jsonl"), []byte(batch(
		`"spanId":"response","parentSpanId":"stream","name":"response.completed","attributes":[{"key":"gen_ai.usage.input_tokens","value":{"intValue":1000}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":200}}]`)))
	intelPath := filepath.Join(t.TempDir(), "models.json")
	writeBytes(t, intelPath, []byte(`{"schema_version":"1","pack_version":"test","generated_at":"2026-12-26T00:00:00Z","currency":"USD","models":{"azure/test-model":{"provider":"azure","tier":"mid","input_per_1m":2,"output_per_1m":8}}}`))

	args := []string{"analyze", dir, "--intel", intelPath, "--since", "2026-12-30"}
	for _, tc := range []struct {
		name     string
		attrs    []testAttribute
		fallback string
		config   string
	}{
		{
			name: "inherits metadata by default",
			attrs: []testAttribute{
				{"gen_ai.request.model", "stringValue", "test-model"},
				{"gen_ai.provider.name", "stringValue", "azure.ai.openai"},
			},
		},
		{
			name:     "accepts explicit fallback when provider is absent",
			attrs:    []testAttribute{{"model", "stringValue", "test-model"}},
			fallback: "azure",
		},
		{
			name:   "uses the TOML fallback",
			attrs:  []testAttribute{{"model", "stringValue", "test-model"}},
			config: "azure",
		},
		{
			name:     "command-line fallback overrides TOML",
			attrs:    []testAttribute{{"model", "stringValue", "test-model"}},
			config:   "openai",
			fallback: "azure",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeRequestArchive(tc.attrs...)
			var stdout, stderr bytes.Buffer
			runArgs := args
			if tc.config != "" {
				config := writeFile(t, t.TempDir(), "ashline.toml", fmt.Sprintf("provider_fallback = %q\n", tc.config))
				runArgs = append(runArgs, "--config", config)
				if code := run(append(runArgs, "--provider-fallback="), nil, &stdout, &stderr); code != 0 ||
					!strings.Contains(stderr.String(), "1 GenAI usage spans are missing a provider") {
					t.Fatalf("CLI did not clear the fallback: code=%d stderr=%q", code, stderr.String())
				}
				stdout.Reset()
				stderr.Reset()
			}
			if tc.fallback != "" && tc.config == "" {
				if code := run(args, nil, &stdout, &stderr); code != 0 ||
					!strings.Contains(stderr.String(), "1 GenAI usage spans are missing a provider") {
					t.Fatalf("missing provider diagnostic: code=%d stderr=%q", code, stderr.String())
				}
				stdout.Reset()
				stderr.Reset()
			}
			if tc.fallback != "" {
				runArgs = append(runArgs, "--provider-fallback", tc.fallback)
			}
			if code := run(runArgs, nil, &stdout, &stderr); code != 0 ||
				stderr.Len() > 0 || !strings.Contains(stdout.String(), "test-model") ||
				!strings.Contains(stdout.String(), "Calls: 1") || !strings.Contains(stdout.String(), "$0.0036") {
				t.Fatalf("unexpected analysis: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}
