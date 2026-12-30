package event

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func otlpBatch(spans ...map[string]any) string {
	resource := map[string]any{
		"resource": map[string]any{"attributes": []any{
			testAttr("service.name", "stringValue", "support-api"),
			testAttr("deployment.environment.name", "stringValue", "production"),
		}},
		"scopeSpans": []any{map[string]any{"spans": spans}},
	}
	encoded, err := json.Marshal(map[string]any{"resourceSpans": []any{resource}})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func testAttr(key, field string, value any) map[string]any {
	return map[string]any{"key": key, "value": map[string]any{field: value}}
}

func testSpan(id string, attrs ...map[string]any) map[string]any {
	return map[string]any{
		"traceId":           "a218ad69cb3a0ed3b5f04634b45fd001",
		"spanId":            id,
		"startTimeUnixNano": "1798632000000000000",
		"endTimeUnixNano":   "1798632000400000000",
		"attributes":        attrs,
	}
}

func inferenceAttrs(operation string) []map[string]any {
	return []map[string]any{
		testAttr("gen_ai.operation.name", "stringValue", operation),
		testAttr("gen_ai.provider.name", "stringValue", "anthropic"),
		testAttr("gen_ai.response.model", "stringValue", "claude-sonnet-4-5"),
		testAttr("gen_ai.usage.input_tokens", "intValue", "10000"),
		testAttr("gen_ai.usage.output_tokens", "intValue", 100),
	}
}

func TestScanEvents_StandardInferenceMapping(t *testing.T) {
	attrs := append(inferenceAttrs("chat"),
		testAttr("gen_ai.request.model", "stringValue", "requested"),
		testAttr("gen_ai.usage.cache_read.input_tokens", "intValue", 1000),
		testAttr("gen_ai.usage.cache_write.input_tokens", "intValue", 8000),
		testAttr("gen_ai.usage.cache_creation.input_tokens", "intValue", 100),
		testAttr("gen_ai.usage.reasoning.output_tokens", "intValue", 0),
		testAttr("gen_ai.usage.reasoning_tokens", "intValue", 40),
		testAttr("gen_ai.request.reasoning.level", "stringValue", "high"),
		testAttr("gen_ai.request.reasoning_effort", "stringValue", "low"),
		testAttr("gen_ai.request.stream", "boolValue", false),
		testAttr("gen_ai.agent.name", "stringValue", "refund-review"),
		testAttr("app.feature", "stringValue", "custom-feature"),
		testAttr("http.response.status_code", "intValue", 429),
		testAttr("gen_ai.input.messages", "intValue", "NOT_A_NUMBER"),
	)
	span := testSpan("aab4109f31846001", attrs...)
	span["events"] = []any{map[string]any{"name": "gen_ai.content.prompt", "attributes": "secret"}}
	var events []Event
	stats, err := ScanEvents(strings.NewReader(otlpBatch(span)), "", func(ev Event) { events = append(events, ev) })
	if err != nil || stats != (ScanStats{ValidEvents: 1}) || len(events) != 1 {
		t.Fatalf("unexpected scan: stats=%+v events=%+v err=%v", stats, events, err)
	}
	ev := events[0]
	if ev.EventID != "a218ad69cb3a0ed3b5f04634b45fd001:aab4109f31846001" || ev.AppID != "support-api" ||
		ev.Provider != "anthropic" || ev.Model != "claude-sonnet-4-5" || ev.TokensIn != 10000 || ev.TokensOut != 100 ||
		ev.TS != time.Unix(0, 1798632000400000000).UTC() || ev.LatencyMS == nil || *ev.LatencyMS != 400 {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.Env == nil || *ev.Env != "production" || ev.Feature == nil || *ev.Feature != "refund-review" ||
		ev.TokensCached == nil || *ev.TokensCached != 1000 || ev.TokensCacheWrite == nil || *ev.TokensCacheWrite != 8000 ||
		ev.TokensReasoning == nil || *ev.TokensReasoning != 0 || ev.ReasoningEffort == nil || *ev.ReasoningEffort != "high" ||
		ev.IsStream == nil || *ev.IsStream || ev.OutcomeStatus == nil || *ev.OutcomeStatus != "error" {
		t.Fatalf("unexpected optional metadata: %+v", ev)
	}
}

func TestScanEvents_LegacyUsageAndFeatureScope(t *testing.T) {
	attrs := []map[string]any{
		testAttr("gen_ai.system", "stringValue", "gcp.vertex_ai"),
		testAttr("gen_ai.request.model", "stringValue", "gemini-2.5-pro"),
		testAttr("gen_ai.usage.prompt_tokens", "intValue", "10000"),
		testAttr("gen_ai.usage.completion_tokens", "intValue", "100"),
		testAttr("gen_ai.usage.cache_creation.input_tokens", "intValue", 8000),
		testAttr("gen_ai.usage.reasoning_tokens", "intValue", 40),
		testAttr("gen_ai.agent.name", "stringValue", "default-agent"),
	}
	span := testSpan("aab4109f31846001", attrs...)
	parent := testSpan("aab4109f31846002", append(inferenceAttrs("invoke_workflow"),
		testAttr("app.feature", "stringValue", "parent-only"))...)
	span["parentSpanId"] = parent["spanId"]
	var events []Event
	stats, err := ScanEvents(strings.NewReader(otlpBatch(parent, span)), "app.feature", func(ev Event) { events = append(events, ev) })
	if err != nil || stats != (ScanStats{ValidEvents: 1, IgnoredLines: 1}) || len(events) != 1 {
		t.Fatalf("unexpected scan: stats=%+v events=%+v err=%v", stats, events, err)
	}
	ev := events[0]
	if ev.Provider != "vertex" || ev.Model != "gemini-2.5-pro" ||
		ev.TokensCacheWrite == nil || *ev.TokensCacheWrite != 8000 || ev.TokensReasoning == nil || *ev.TokensReasoning != 40 ||
		ev.Feature != nil || ev.IsStream != nil {
		t.Fatalf("unexpected event: %+v", ev)
	}
}

func TestScanEvents_IncompleteInvalidAndNonInference(t *testing.T) {
	attrs := inferenceAttrs("text_completion")
	partial := testSpan("aab4109f31846001", attrs[:len(attrs)-1]...)
	invalid := testSpan("aab4109f31846002", append(inferenceAttrs("chat"),
		testAttr("gen_ai.usage.input_tokens", "intValue", -1),
		testAttr("gen_ai.usage.prompt_tokens", "intValue", 100))...)
	agent := testSpan("aab4109f31846003", inferenceAttrs("invoke_agent")...)
	embedding := testSpan("aab4109f31846004", inferenceAttrs("embeddings")...)
	retired := testSpan("aab4109f31846006", append(inferenceAttrs("chat"),
		testAttr("ashline.marker", "stringValue", "event.v1"))...)
	zero := testSpan("aab4109f31846005", append(inferenceAttrs("generate_content"),
		testAttr("gen_ai.usage.output_tokens", "intValue", 0))...)
	noID := testSpan("", inferenceAttrs("chat")...)
	noise := `{"resourceLogs":[{"scopeLogs":[]}]}\n{"event_id":"legacy","tokens_in":1,"tokens_out":0}\n`
	var events []Event
	stats, err := ScanEvents(strings.NewReader(strings.ReplaceAll(noise, "\\n", "\n")+otlpBatch(partial, invalid, agent, embedding, zero, noID, retired)), "",
		func(ev Event) { events = append(events, ev) })
	want := ScanStats{ValidEvents: 1, SkippedLines: 3, IgnoredLines: 5, MissingUsageSpans: 1}
	if err != nil || stats != want || len(events) != 1 || events[0].TokensOut != 0 {
		t.Fatalf("unexpected scan: stats=%+v events=%+v err=%v", stats, events, err)
	}
}

func TestScanEvents_RejectContentKeys(t *testing.T) {
	for _, key := range []string{"gen_ai.input.messages.0.content", "gen_ai.system_instructions", "http.request.header.authorization", "api_key"} {
		t.Run(key, func(t *testing.T) {
			_, err := ScanEvents(strings.NewReader(""), key, nil)
			if err == nil {
				t.Fatal("expected content key to be rejected")
			}
		})
	}
}

func TestScanEvents_OversizedLineIsSkipped(t *testing.T) {
	input := strings.Repeat("x", MaxLineBytes+1) + "\n" + otlpBatch(testSpan("aab4109f31846001", inferenceAttrs("chat")...))
	stats, err := ScanEvents(strings.NewReader(input), "", nil)
	if err != nil || stats != (ScanStats{ValidEvents: 1, SkippedLines: 1}) {
		t.Fatalf("unexpected scan: %+v, %v", stats, err)
	}
}

func TestScanEvents_SupportedTraceEnvelopes(t *testing.T) {
	batch := otlpBatch(testSpan("aab4109f31846001", inferenceAttrs("chat")...))
	quote := func(value string) string {
		encoded, _ := json.Marshal(value)
		return string(encoded)
	}
	for name, input := range map[string]string{
		"docker":           fmt.Sprintf(`{"log":%s}`, quote(batch)),
		"gcp struct":       fmt.Sprintf(`{"jsonPayload":%s}`, batch),
		"gcp text":         fmt.Sprintf(`{"textPayload":%s}`, quote(batch)),
		"azure struct":     fmt.Sprintf(`{"properties":%s}`, batch),
		"azure text":       fmt.Sprintf(`{"ResultDescription":%s}`, quote(batch)),
		"cloudwatch":       fmt.Sprintf(`{"messageType":"DATA_MESSAGE","logEvents":[{"message":%s}]}`, quote(batch)),
		"cri full":         "2026-12-30T12:00:00Z stdout F " + batch,
		"timestamp prefix": "2026-12-30T12:00:00Z " + batch,
	} {
		t.Run(name, func(t *testing.T) {
			stats, err := ScanEvents(strings.NewReader(input), "", nil)
			if err != nil || stats != (ScanStats{ValidEvents: 1}) {
				t.Fatalf("unexpected scan: %+v, %v", stats, err)
			}
		})
	}
	stats, err := ScanEvents(bytes.NewBufferString(batch+batch), "", nil)
	if err != nil || stats != (ScanStats{ValidEvents: 2}) {
		t.Fatalf("unexpected concatenated batch scan: %+v, %v", stats, err)
	}
}
