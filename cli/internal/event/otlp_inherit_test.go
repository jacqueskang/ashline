package event

import (
	"strings"
	"testing"
)

func childSpan(id, parent string, attrs ...map[string]any) map[string]any {
	span := testSpan(id, attrs...)
	span["parentSpanId"] = parent
	return span
}

func TestGenAIUsageInheritsMetadataAcrossReaders(t *testing.T) {
	response := childSpan("response", "stream",
		testAttr("gen_ai.usage.input_tokens", "intValue", 100),
		testAttr("gen_ai.usage.output_tokens", "intValue", 20),
		testAttr("gen_ai.usage.cache_read.input_tokens", "intValue", 50),
		testAttr("gen_ai.usage.reasoning.output_tokens", "intValue", 5))
	stream := childSpan("stream", "request")
	request := testSpan("request", testAttr("model", "stringValue", "test-model"))

	for _, tc := range []struct {
		name         string
		provider     string
		includeModel bool
		want         ScanStats
	}{
		{"fallback provider", "azure.ai.openai", true, ScanStats{ValidEvents: 1, IgnoredLines: 3}},
		{"missing provider", "", true, ScanStats{SkippedLines: 1, IgnoredLines: 3, MissingProviderSpans: 1}},
		{"missing parent", "azure", false, ScanStats{SkippedLines: 1, IgnoredLines: 2, MissingModelSpans: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []Event
			s := NewScanner(tc.provider,
				func(ev Event) { events = append(events, ev) })
			otherService := strings.Replace(otlpBatch(request), "support-api", "other-service", 1)
			batches := []string{otlpBatch(response), otlpBatch(stream), otherService}
			if tc.includeModel {
				batches = append(batches, otlpBatch(request))
			}
			for _, batch := range batches {
				if err := s.Scan(strings.NewReader(batch)); err != nil {
					t.Fatal(err)
				}
			}
			if stats := s.Finish(); stats != tc.want || len(events) != tc.want.ValidEvents {
				t.Fatalf("got stats %+v and %d events, want %+v", stats, len(events), tc.want)
			}
			if tc.want.ValidEvents == 1 {
				ev := events[0]
				if ev.AppID != "support-api" || ev.Provider != "azure" || ev.Model != "test-model" ||
					ev.TokensIn != 100 || ev.TokensOut != 20 || ev.TokensCached == nil || *ev.TokensCached != 50 ||
					ev.TokensReasoning == nil || *ev.TokensReasoning != 5 {
					t.Fatalf("unexpected event: %+v", ev)
				}
			}
		})
	}
}

func TestGenAIUsageInheritanceHonorsInferenceBoundaries(t *testing.T) {
	request := testSpan("request", inferenceAttrs("chat")...)
	usage := []map[string]any{
		testAttr("gen_ai.usage.input_tokens", "intValue", 10000),
		testAttr("gen_ai.usage.output_tokens", "intValue", 100),
	}
	response := childSpan("response", "request", usage...)
	embedding := childSpan("embedding", "request", append(usage,
		testAttr("gen_ai.operation.name", "stringValue", "embeddings"))...)
	separateCall := childSpan("separate", "request", append(usage,
		testAttr("gen_ai.operation.name", "stringValue", "chat"),
		testAttr("gen_ai.request.model", "stringValue", "different-model"))...)
	parent := testSpan("parent", testAttr("gen_ai.request.model", "stringValue", "test-model"),
		testAttr("gen_ai.provider.name", "stringValue", "openai"))
	otherResponse := childSpan("other-response", "parent", usage...)
	distinctUsage := childSpan("more-usage", "request",
		testAttr("gen_ai.usage.input_tokens", "intValue", 23),
		testAttr("gen_ai.usage.output_tokens", "intValue", 7))

	var events []Event
	s := NewScanner("azure",
		func(ev Event) { events = append(events, ev) })
	if err := s.Scan(strings.NewReader(otlpBatch(response, embedding, separateCall, otherResponse, parent, request, distinctUsage))); err != nil {
		t.Fatal(err)
	}
	if stats := s.Finish(); stats != (ScanStats{ValidEvents: 4, IgnoredLines: 3}) || len(events) != 4 {
		t.Fatalf("got stats %+v and %d events", stats, len(events))
	}
	if events[1].Model != "different-model" || events[1].Provider != "azure" ||
		events[2].Model != "test-model" || events[2].Provider != "openai" ||
		events[3].TokensIn != 23 || events[3].Provider != "anthropic" {
		t.Fatalf("unexpected attribution for the separate calls: %+v", events)
	}
}

func TestGenAIUsageSeparatesMetadataParentsFromSpansMissingUsage(t *testing.T) {
	metadata := inferenceAttrs("chat")[:3]
	parent := testSpan("request", metadata...)
	standalone := testSpan("standalone", metadata...)
	response := childSpan("response", "request",
		testAttr("gen_ai.usage.input_tokens", "intValue", 100),
		testAttr("gen_ai.usage.output_tokens", "intValue", 20))
	stats, err := ScanEvents(strings.NewReader(otlpBatch(parent, standalone, response)), nil)
	want := ScanStats{ValidEvents: 1, IgnoredLines: 1, SkippedLines: 1, MissingUsageSpans: 1}
	if err != nil || stats != want {
		t.Fatalf("got stats %+v, want %+v, error %v", stats, want, err)
	}
}
