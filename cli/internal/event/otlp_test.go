package event

import (
	"strings"
	"testing"
)

func TestScanEvents_OTLPResourceSpans_AshlineScopeAndMarker(t *testing.T) {
	// Scope "ashline" with Proto3 string intValues, resource fallbacks, and derived latency.
	line1 := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"billing-api"}},{"key":"deployment.environment.name","value":{"stringValue":"prod"}}]},"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"abc","spanId":"001","startTimeUnixNano":"1766484000000000000","endTimeUnixNano":"1766484000250000000","attributes":[{"key":"ashline.marker","value":{"stringValue":"event.v1"}},{"key":"gen_ai.provider.name","value":{"stringValue":"anthropic"}},{"key":"gen_ai.response.model","value":{"stringValue":"claude-sonnet-4-5"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":"2000"}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":300}},{"key":"gen_ai.usage.cache_read.input_tokens","value":{"intValue":"500"}},{"key":"gen_ai.usage.cache_creation.input_tokens","value":{"intValue":"200"}},{"key":"ashline.feature","value":{"stringValue":"invoice-qa"}},{"key":"ashline.team","value":{"stringValue":"finops"}},{"key":"ashline.status_code","value":{"intValue":200}},{"key":"ashline.is_stream","value":{"boolValue":true}},{"key":"ashline.outcome_status","value":{"stringValue":"success"}}]}]}]}]}`

	// Custom scope carrying explicit ashline.marker == "event.v1" and ashline.event_id.
	line2 := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"custom-bridge"},"spans":[{"traceId":"def","spanId":"002","endTimeUnixNano":1766484060000000000,"attributes":[{"key":"ashline.marker","value":{"stringValue":"event.v1"}},{"key":"ashline.event_id","value":{"stringValue":"evt-custom-2"}},{"key":"ashline.app_id","value":{"stringValue":"support-bot"}},{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4.1-mini"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":100}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":20}}]}]}]}]}`

	var got []Event
	stats, err := ScanEvents(strings.NewReader(line1+"\n"+line2+"\n"), func(ev Event) {
		got = append(got, ev)
	})
	if err != nil {
		t.Fatalf("ScanEvents error: %v", err)
	}
	if len(got) != 2 || stats.ValidEvents != 2 || stats.SkippedLines != 0 || stats.IgnoredLines != 0 {
		t.Fatalf("unexpected result: len=%d stats=%+v", len(got), stats)
	}

	e0 := got[0]
	if e0.EventID != "abc:001" || e0.AppID != "billing-api" || e0.Provider != "anthropic" || e0.Model != "claude-sonnet-4-5" {
		t.Fatalf("unexpected span 0 mapping: %+v", e0)
	}
	if e0.TokensIn != 2000 || e0.TokensOut != 300 || e0.TokensCached == nil || *e0.TokensCached != 500 || e0.TokensCacheWrite == nil || *e0.TokensCacheWrite != 200 {
		t.Fatalf("unexpected token mapping: %+v", e0)
	}
	if e0.Env == nil || *e0.Env != "prod" || e0.Feature == nil || *e0.Feature != "invoice-qa" || e0.Team == nil || *e0.Team != "finops" {
		t.Fatalf("unexpected attribution mapping: %+v", e0)
	}
	if e0.LatencyMS == nil || *e0.LatencyMS != 250 || e0.IsStream == nil || !*e0.IsStream || e0.StatusCode == nil || *e0.StatusCode != 200 {
		t.Fatalf("unexpected metadata mapping: %+v", e0)
	}

	e1 := got[1]
	if e1.EventID != "evt-custom-2" || e1.AppID != "support-bot" || e1.Provider != "openai" {
		t.Fatalf("unexpected span 1 mapping: %+v", e1)
	}
}

func TestScanEvents_OTLPResourceLogs_AttributesAndBodyJSON(t *testing.T) {
	bodyJSON := `{\"ashline\":\"event.v1\",\"schema_version\":\"1\",\"event_id\":\"log-body-1\",\"ts\":\"2026-12-23T10:00:00Z\",\"app_id\":\"worker\",\"provider\":\"openai\",\"model\":\"gpt-4.1-mini\",\"tokens_in\":50,\"tokens_out\":10}`
	line := `{"resourceLogs":[{"scopeLogs":[{"scope":{"name":"filelog"},"logRecords":[{"body":{"stringValue":"` + bodyJSON + `"}},{"body":{"stringValue":"INFO normal app log"}}]},{"scope":{"name":"ashline"},"logRecords":[{"timeUnixNano":"1766484120000000000","attributes":[{"key":"ashline.marker","value":{"stringValue":"event.v1"}},{"key":"ashline.event_id","value":{"stringValue":"log-attr-1"}},{"key":"ashline.app_id","value":{"stringValue":"api"}},{"key":"gen_ai.provider.name","value":{"stringValue":"mistral"}},{"key":"gen_ai.response.model","value":{"stringValue":"mistral-5-nano"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":80}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":15}}]}]}]}]}`

	var got []Event
	stats, err := ScanEvents(strings.NewReader(line+"\n"), func(ev Event) {
		got = append(got, ev)
	})
	if err != nil {
		t.Fatalf("ScanEvents error: %v", err)
	}
	if len(got) != 2 || stats.SkippedLines != 0 || stats.IgnoredLines != 1 {
		t.Fatalf("expected 2 valid, 0 skipped, 1 ignored; got len=%d stats=%+v", len(got), stats)
	}
	if got[0].EventID != "log-body-1" || got[1].EventID != "log-attr-1" || got[1].Provider != "mistral" {
		t.Fatalf("unexpected log events: %+v", got)
	}
}

func TestScanEvents_OTLPIgnoresNonAshlineAndThirdPartyGenAI(t *testing.T) {
	// HTTP span, Vercel AI SDK span, and OpenLLMetry span must all be ignored (not parsed, not skipped).
	line := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"opentelemetry.instrumentation.http"},"spans":[{"traceId":"t1","spanId":"s1","attributes":[{"key":"http.method","value":{"stringValue":"GET"}}]}]},{"scope":{"name":"ai"},"spans":[{"traceId":"t2","spanId":"s2","attributes":[{"key":"ai.model.id","value":{"stringValue":"gpt-4o"}},{"key":"ai.usage.promptTokens","value":{"intValue":500}},{"key":"ai.usage.completionTokens","value":{"intValue":100}}]}]},{"scope":{"name":"openllmetry"},"spans":[{"traceId":"t3","spanId":"s3","attributes":[{"key":"gen_ai.system","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":500}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":100}}]}]}]}]}`

	var got int
	stats, err := ScanEvents(strings.NewReader(line+"\n"), func(ev Event) {
		got++
	})
	if err != nil {
		t.Fatalf("ScanEvents error: %v", err)
	}
	if got != 0 || stats.ValidEvents != 0 || stats.SkippedLines != 0 || stats.IgnoredLines != 3 {
		t.Fatalf("expected 0 valid, 0 skipped, 3 ignored; got valid=%d stats=%+v", got, stats)
	}
}

func TestScanEvents_OTLPZeroPayloadAndValidation(t *testing.T) {
	// Span with forbidden prompt attribute must be rejected (skipped).
	badPrompt := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"b1","spanId":"s1","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":10}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":5}},{"key":"gen_ai.prompt","value":{"stringValue":"TOP_SECRET_PROMPT"}}]}]}]}]}`
	// Bad marker version must be rejected.
	badMarker := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"b2","spanId":"s2","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"ashline.marker","value":{"stringValue":"event.v2"}},{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":10}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":5}}]}]}]}]}`
	// Negative tokens must be rejected.
	badTokens := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"b3","spanId":"s3","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":-1}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":5}}]}]}]}]}`
	// Secret inside span.events must never be decoded or leaked (event itself still valid if attributes are clean).
	withEvents := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"ok1","spanId":"s1","endTimeUnixNano":"1766484000000000000","events":[{"name":"gen_ai.content.prompt","attributes":[{"key":"gen_ai.prompt","value":{"stringValue":"IGNORED_SPAN_EVENT"}}]}],"attributes":[{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4.1-mini"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":10}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":5}}]}]}]}]}`

	input := strings.Join([]string{badPrompt, badMarker, badTokens, withEvents}, "\n")
	var got []Event
	stats, err := ScanEvents(strings.NewReader(input), func(ev Event) {
		got = append(got, ev)
	})
	if err != nil {
		t.Fatalf("ScanEvents error: %v", err)
	}
	if len(got) != 1 || got[0].EventID != "ok1:s1" || stats.SkippedLines != 3 {
		t.Fatalf("expected 1 valid (ok1:s1) and 3 skipped, got len=%d stats=%+v", len(got), stats)
	}
}

func TestParseOTLPLine_ReasoningMetadata(t *testing.T) {
	line := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"r1","spanId":"s1","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"o4-mini"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":40}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":20}},{"key":"gen_ai.usage.reasoning_tokens","value":{"intValue":12}},{"key":"gen_ai.request.reasoning_effort","value":{"stringValue":"high"}},{"key":"ashline.uses_tools","value":{"boolValue":true}},{"key":"ashline.uses_structured_output","value":{"boolValue":false}}]}]}]}]}`
	events, skipped, ignored := ParseOTLPLine([]byte(line))
	if skipped != 0 || ignored != 0 || len(events) != 1 {
		t.Fatalf("unexpected parse result: events=%d skipped=%d ignored=%d", len(events), skipped, ignored)
	}
	ev := events[0]
	if ev.TokensReasoning == nil || *ev.TokensReasoning != 12 || ev.ReasoningEffort == nil || *ev.ReasoningEffort != "high" || ev.UsesTools == nil || !*ev.UsesTools || ev.UsesStructuredOutput == nil || *ev.UsesStructuredOutput {
		t.Fatalf("unexpected reasoning metadata: %+v", ev)
	}
}

func TestParseOTLPLine_UnknownAttributeIgnoredSafely(t *testing.T) {
	// Non-sensitive extra host attributes (e.g. thread.id) must not drop a valid Ashline span.
	validExtra := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"r3","spanId":"s3","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"o4-mini"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":40}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":20}},{"key":"thread.id","value":{"stringValue":"42"}}]}]}]}]}`
	events, skipped, ignored := ParseOTLPLine([]byte(validExtra))
	if len(events) != 1 || skipped != 0 || ignored != 0 {
		t.Fatalf("non-sensitive extra host attribute should be ignored safely: events=%d skipped=%d ignored=%d", len(events), skipped, ignored)
	}

	line := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"ashline"},"spans":[{"traceId":"r2","spanId":"s2","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.response.model","value":{"stringValue":"o4-mini"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":40}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":20}},{"key":"ashline.uses_tools","value":{"stringValue":"not-bool"}}]}]}]}]}`
	events, skipped, ignored = ParseOTLPLine([]byte(line))
	if len(events) != 0 || skipped != 1 || ignored != 0 {
		t.Fatalf("invalid optional attribute should reject Ashline event: events=%d skipped=%d ignored=%d", len(events), skipped, ignored)
	}
}
