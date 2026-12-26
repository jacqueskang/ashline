package event

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseJSONL_SchemaFixtures(t *testing.T) {
	validPath := filepath.Join("..", "..", "..", "schema", "examples", "valid.jsonl")
	validFile, err := os.Open(validPath)
	if err != nil {
		t.Fatalf("open valid.jsonl: %v", err)
	}
	defer validFile.Close()

	validRes, err := ParseJSONL(validFile)
	if err != nil {
		t.Fatalf("ParseJSONL(valid.jsonl) unexpected error: %v", err)
	}
	if len(validRes.Events) != 3 {
		t.Fatalf("expected 3 valid events, got %d", len(validRes.Events))
	}
	if validRes.SkippedLines != 0 {
		t.Fatalf("expected 0 skipped lines, got %d", validRes.SkippedLines)
	}

	// Verify optional fields parsed accurately on second and third valid events.
	if validRes.Events[0].Feature != nil {
		t.Errorf("event 0 expected nil feature, got %q", *validRes.Events[0].Feature)
	}
	if validRes.Events[1].TokensCached == nil || *validRes.Events[1].TokensCached != 1200 {
		t.Errorf("event 1 expected tokens_cached=1200, got %v", validRes.Events[1].TokensCached)
	}
	if validRes.Events[1].IsStream == nil || !*validRes.Events[1].IsStream {
		t.Errorf("event 1 expected is_stream=true")
	}
	if validRes.Events[2].TokensCacheWrite == nil || *validRes.Events[2].TokensCacheWrite != 800 {
		t.Errorf("event 2 expected tokens_cache_write=800, got %v", validRes.Events[2].TokensCacheWrite)
	}
	// +01:00 offset should be normalized to UTC.
	if got := validRes.Events[2].TS.Hour(); got != 14 {
		t.Errorf("event 2 expected UTC hour 14, got %d", got)
	}

	invalidPath := filepath.Join("..", "..", "..", "schema", "examples", "invalid.jsonl")
	invalidFile, err := os.Open(invalidPath)
	if err != nil {
		t.Fatalf("open invalid.jsonl: %v", err)
	}
	defer invalidFile.Close()

	invalidRes, err := ParseJSONL(invalidFile)
	if err != nil {
		t.Fatalf("ParseJSONL(invalid.jsonl) unexpected error: %v", err)
	}
	if len(invalidRes.Events) != 0 {
		t.Fatalf("expected 0 valid events from invalid.jsonl, got %d", len(invalidRes.Events))
	}
	if invalidRes.SkippedLines != 5 {
		t.Fatalf("expected 5 skipped lines from invalid.jsonl, got %d", invalidRes.SkippedLines)
	}
}

func TestParseLine_ValidationEdges(t *testing.T) {
	base := `{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"openai","model":"gpt-4o-mini","tokens_in":10,"tokens_out":5`

	cases := []struct {
		name    string
		line    string
		wantErr bool
	}{
		{"minimal valid", base + `}`, false},
		{"valid with ashline marker", base + `,"ashline":"event.v1"}`, false},
		{"invalid ashline marker version", base + `,"ashline":"event.v2"}`, true},
		{"null ashline marker", base + `,"ashline":null}`, true},
		{"provider allowed chars", `{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"aws.bedrock_v2-eu","model":"m","tokens_in":0,"tokens_out":0}`, false},
		{"provider uppercase rejected", `{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"OpenAI","model":"m","tokens_in":0,"tokens_out":0}`, true},
		{"provider leading dash rejected", `{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"-openai","model":"m","tokens_in":0,"tokens_out":0}`, true},
		{"unknown field prompt", base + `,"prompt":"secret"}`, true},
		{"unknown field response", base + `,"response":"secret"}`, true},
		{"unknown field api_key", base + `,"api_key":"sk-123"}`, true},
		{"null optional feature", base + `,"feature":null}`, true},
		{"new metadata valid", base + `,"tokens_reasoning":7,"reasoning_effort":"high","uses_tools":true,"uses_structured_output":false}`, false},
		{"negative reasoning tokens", base + `,"tokens_reasoning":-1}`, true},
		{"reasoning effort too long", base + `,"reasoning_effort":"` + strings.Repeat("h", 33) + `"}`, true},
		{"tools must be boolean", base + `,"uses_tools":"true"}`, true},
		{"structured output must be boolean", base + `,"uses_structured_output":null}`, true},
		{"empty optional feature", base + `,"feature":""}`, true},
		{"max length feature ok", base + `,"feature":"` + strings.Repeat("a", 128) + `"}`, false},
		{"too long feature", base + `,"feature":"` + strings.Repeat("a", 129) + `"}`, true},
		{"too long event_id", `{"schema_version":"1","event_id":"` + strings.Repeat("x", 129) + `","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"openai","model":"m","tokens_in":0,"tokens_out":0}`, true},
		{"too long env", base + `,"env":"` + strings.Repeat("p", 65) + `"}`, true},
		{"too long provider", `{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"` + strings.Repeat("p", 65) + `","model":"m","tokens_in":0,"tokens_out":0}`, true},
		{"negative tokens_cached", base + `,"tokens_cached":-1}`, true},
		{"negative tokens_cache_write", base + `,"tokens_cache_write":-1}`, true},
		{"negative latency_ms", base + `,"latency_ms":-1}`, true},
		{"negative retry_count", base + `,"retry_count":-1}`, true},
		{"float tokens_in", `{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"openai","model":"m","tokens_in":1.5,"tokens_out":0}`, true},
		{"status_code 0 ok", base + `,"status_code":0}`, false},
		{"status_code 599 ok", base + `,"status_code":599}`, false},
		{"status_code 600 rejected", base + `,"status_code":600}`, true},
		{"status_code -1 rejected", base + `,"status_code":-1}`, true},
		{"outcome success ok", base + `,"outcome_status":"success"}`, false},
		{"outcome error ok", base + `,"outcome_status":"error"}`, false},
		{"outcome timeout ok", base + `,"outcome_status":"timeout"}`, false},
		{"outcome cancelled ok", base + `,"outcome_status":"cancelled"}`, false},
		{"outcome unknown rejected", base + `,"outcome_status":"pending"}`, true},
		{"invalid ts date", `{"schema_version":"1","event_id":"e1","ts":"2026-13-45T15:30:00Z","app_id":"app","provider":"openai","model":"m","tokens_in":0,"tokens_out":0}`, true},
		{"lowercase z ts rejected", `{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00z","app_id":"app","provider":"openai","model":"m","tokens_in":0,"tokens_out":0}`, true},
		{"trailing garbage rejected", base + `} {}`, true},
		{"wrong schema_version", `{"schema_version":"2","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"openai","model":"m","tokens_in":0,"tokens_out":0}`, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseLine([]byte(tc.line))
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}
		})
	}

	parsed, err := ParseLine([]byte(base + `,"tokens_reasoning":7,"reasoning_effort":"high","uses_tools":true,"uses_structured_output":false}`))
	if err != nil {
		t.Fatalf("parse new metadata: %v", err)
	}
	if parsed.TokensReasoning == nil || *parsed.TokensReasoning != 7 || parsed.ReasoningEffort == nil || *parsed.ReasoningEffort != "high" || parsed.UsesTools == nil || !*parsed.UsesTools || parsed.UsesStructuredOutput == nil || *parsed.UsesStructuredOutput {
		t.Fatalf("new metadata not mapped: %+v", parsed)
	}
	encoded, err := json.Marshal(parsed)
	if err != nil || strings.Contains(string(encoded), "prompt") {
		t.Fatalf("event serialization exposed unexpected data: %s (%v)", encoded, err)
	}
}

func TestParseLine_OptionalReasoningMetadata(t *testing.T) {
	base := `{"schema_version":"1","event_id":"reasoning","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"openai","model":"o4-mini","tokens_in":4,"tokens_out":3}`
	minimal, err := ParseLine([]byte(base))
	if err != nil {
		t.Fatalf("minimal event should still parse: %v", err)
	}
	if minimal.TokensReasoning != nil || minimal.ReasoningEffort != nil || minimal.UsesTools != nil || minimal.UsesStructuredOutput != nil {
		t.Fatalf("new fields should be optional: %+v", minimal)
	}
	base = strings.TrimSuffix(base, "}")
	full, err := ParseLine([]byte(base + `,"tokens_reasoning":2,"reasoning_effort":"high","uses_tools":true,"uses_structured_output":false}`))
	if err != nil {
		t.Fatalf("new fields should parse: %v", err)
	}
	if full.TokensReasoning == nil || *full.TokensReasoning != 2 || full.ReasoningEffort == nil || *full.ReasoningEffort != "high" || full.UsesTools == nil || !*full.UsesTools || full.UsesStructuredOutput == nil || *full.UsesStructuredOutput {
		t.Fatalf("new fields were not mapped correctly: %+v", full)
	}
}

func TestParseJSONL_SkipsBlankLinesAndCountsInvalid(t *testing.T) {
	input := strings.Join([]string{
		"",
		"   ",
		`{"schema_version":"1","event_id":"e1","ts":"2026-12-23T15:30:00Z","app_id":"app","provider":"openai","model":"gpt-4o-mini","tokens_in":100,"tokens_out":20}`,
		`not json at all`,
		`{"schema_version":"1","event_id":"e2","ts":"2026-12-23T15:31:00Z","app_id":"app","provider":"openai","model":"gpt-4o","tokens_in":200,"tokens_out":30}`,
		"",
	}, "\n")

	res, err := ParseJSONL(strings.NewReader(input))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("expected 2 valid events, got %d", len(res.Events))
	}
	if res.SkippedLines != 1 {
		t.Fatalf("expected 1 skipped line, got %d", res.SkippedLines)
	}
}
