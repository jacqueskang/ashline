package event

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func wrapJSONString(t *testing.T, key, value string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{key: value})
	if err != nil {
		t.Fatalf("marshal %s wrapper: %v", key, err)
	}
	return string(b)
}

func TestScanEvents_EnvelopesAndMixedNoise(t *testing.T) {
	raw1 := `{"schema_version":"1","event_id":"e-raw","ts":"2026-12-23T10:00:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw2 := `{"schema_version":"1","event_id":"e-cri-out","ts":"2026-12-23T10:01:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw3 := `{"schema_version":"1","event_id":"e-cri-err","ts":"2026-12-23T10:02:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw4 := `{"schema_version":"1","event_id":"e-cw-prefix","ts":"2026-12-23T10:03:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw5 := `{"schema_version":"1","event_id":"e-docker","ts":"2026-12-23T10:04:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw6 := `{"schema_version":"1","event_id":"e-cw-msg","ts":"2026-12-23T10:05:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw7 := `{"schema_version":"1","event_id":"e-msg","ts":"2026-12-23T10:06:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw8 := `{"schema_version":"1","event_id":"e-gcp-json","ts":"2026-12-23T10:07:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw9 := `{"schema_version":"1","event_id":"e-gcp-text","ts":"2026-12-23T10:08:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw10 := `{"schema_version":"1","event_id":"e-cw-batch-1","ts":"2026-12-23T10:09:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw11 := `{"schema_version":"1","event_id":"e-cw-batch-2","ts":"2026-12-23T10:10:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw12 := `{"schema_version":"1","event_id":"e-fh-1","ts":"2026-12-23T10:11:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	raw13 := `{"schema_version":"1","event_id":"e-fh-2","ts":"2026-12-23T10:12:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`

	cwBatchBytes, err := json.Marshal(map[string]any{
		"messageType": "DATA_MESSAGE",
		"logEvents": []map[string]string{
			{"message": raw10},
			{"message": "INFO unrelated business message"},
			{"message": raw11},
		},
	})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}

	lines := []string{
		"2026-12-23T10:00:00Z INFO server started",
		`{"level":"info","msg":"request completed","path":"/healthz"}`,
		raw1,
		"2026-12-23T10:01:00.123456Z stdout F " + raw2,
		"2026-12-23T10:02:00Z stderr F " + raw3,
		"2026-12-23T10:02:30Z stdout P " + raw2, // partial CRI chunk ignored
		"2026-12-23T10:03:00Z " + raw4,
		wrapJSONString(t, "log", raw5+"\n"),
		wrapJSONString(t, "message", raw6),
		wrapJSONString(t, "msg", raw7),
		`{"insertId":"abc","jsonPayload":` + raw8 + `}`,
		wrapJSONString(t, "textPayload", raw9),
		string(cwBatchBytes),
		raw12 + raw13, // Firehose concatenated JSON without newline
		"",
	}

	var got []string
	stats, err := ScanEvents(strings.NewReader(strings.Join(lines, "\n")), func(ev Event) {
		got = append(got, ev.EventID)
	})
	if err != nil {
		t.Fatalf("ScanEvents unexpected error: %v", err)
	}
	if len(got) != 13 || stats.ValidEvents != 13 {
		t.Fatalf("expected 13 valid events, got %d (stats=%+v, ids=%v)", len(got), stats, got)
	}
	if stats.SkippedLines != 0 {
		t.Fatalf("expected 0 skipped lines on clean noise + envelopes, got %d", stats.SkippedLines)
	}
	if stats.IgnoredLines == 0 {
		t.Fatalf("expected ignored business log lines > 0")
	}
}

func TestScanEvents_ZeroPayloadEnforcedInsideEnvelopes(t *testing.T) {
	badPrompt := `{"schema_version":"1","event_id":"bad1","ts":"2026-12-23T10:00:00Z","app_id":"a","provider":"openai","model":"gpt-4o","tokens_in":10,"tokens_out":5,"prompt":"TOP_SECRET_PROMPT"}`
	badResp := `{"schema_version":"1","event_id":"bad2","ts":"2026-12-23T10:00:00Z","app_id":"a","provider":"openai","model":"gpt-4o","tokens_in":10,"tokens_out":5,"response":"SECRET_OUTPUT"}`
	badMsgs := `{"schema_version":"1","event_id":"bad3","ts":"2026-12-23T10:00:00Z","app_id":"a","provider":"openai","model":"gpt-4o","tokens_in":10,"tokens_out":5,"messages":[{"role":"user","content":"secret"}]}`
	badKey := `{"schema_version":"1","event_id":"bad4","ts":"2026-12-23T10:00:00Z","app_id":"a","provider":"openai","model":"gpt-4o","tokens_in":10,"tokens_out":5,"api_key":"sk-live-secret"}`

	lines := []string{
		"2026-12-23T10:00:00Z stdout F " + badPrompt,
		wrapJSONString(t, "log", badResp+"\n"),
		wrapJSONString(t, "message", badMsgs),
		`{"jsonPayload":` + badKey + `}`,
		badPrompt + badResp,
	}

	var valid int
	stats, err := ScanEvents(strings.NewReader(strings.Join(lines, "\n")), func(ev Event) {
		valid++
	})
	if err != nil {
		t.Fatalf("ScanEvents error: %v", err)
	}
	if valid != 0 || stats.ValidEvents != 0 {
		t.Fatalf("expected 0 valid events for zero-payload violations, got %d", valid)
	}
	if stats.SkippedLines != 6 {
		t.Fatalf("expected 6 skipped violations, got %+v", stats)
	}
}

func TestScanEvents_OversizedLineDoesNotOOMOrAbort(t *testing.T) {
	huge := bytes.Repeat([]byte("X"), MaxLineBytes+1024)
	valid := `{"schema_version":"1","event_id":"after-huge","ts":"2026-12-23T10:00:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":10,"tokens_out":5}`

	var buf bytes.Buffer
	buf.Write(huge)
	buf.WriteByte('\n')
	buf.WriteString(valid)
	buf.WriteByte('\n')

	var got []string
	stats, err := ScanEvents(&buf, func(ev Event) {
		got = append(got, ev.EventID)
	})
	if err != nil {
		t.Fatalf("ScanEvents unexpected error: %v", err)
	}
	if len(got) != 1 || got[0] != "after-huge" {
		t.Fatalf("expected valid event after huge line, got %v", got)
	}
	if stats.IgnoredLines != 1 || stats.SkippedLines != 0 {
		t.Fatalf("expected 1 ignored huge line and 0 skipped, got %+v", stats)
	}
}

func TestScanEvents_MarkerAndSchemaVersionDisambiguation(t *testing.T) {
	marked := `{"ashline":"event.v1","schema_version":"1","event_id":"e-mark","ts":"2026-12-23T10:00:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	legacy := `{"schema_version":"1","event_id":"e-legacy","ts":"2026-12-23T10:01:00Z","app_id":"a","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	// Business log with schema_version must be ignored, not counted as skipped.
	business := `{"schema_version":"2","event":"order.paid","order_id":"ord_123"}`
	// Outer wrapper with its own schema_version must still unwrap inner Ashline event.
	wrapper, err := json.Marshal(map[string]string{
		"schema_version": "2",
		"message":        marked,
	})
	if err != nil {
		t.Fatalf("marshal wrapper: %v", err)
	}
	// Corrupted event carrying explicit ashline marker must be counted as skipped.
	brokenMarked := `{"ashline":"event.v1","schema_version":"1"}`

	lines := []string{
		business,
		string(wrapper),
		legacy,
		brokenMarked,
	}

	var got []string
	stats, err := ScanEvents(strings.NewReader(strings.Join(lines, "\n")), func(ev Event) {
		got = append(got, ev.EventID)
	})
	if err != nil {
		t.Fatalf("ScanEvents unexpected error: %v", err)
	}
	if len(got) != 2 || got[0] != "e-mark" || got[1] != "e-legacy" {
		t.Fatalf("expected [e-mark e-legacy], got %v (stats=%+v)", got, stats)
	}
	if stats.IgnoredLines != 1 || stats.SkippedLines != 1 {
		t.Fatalf("expected ignored=1 skipped=1, got %+v", stats)
	}
}

func TestScanEvents_AzureEnvelopesAndZeroPayload(t *testing.T) {
	e1 := `{"ashline":"event.v1","schema_version":"1","event_id":"az-app-1","ts":"2026-12-23T10:00:00Z","app_id":"svc","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	e2 := `{"ashline":"event.v1","schema_version":"1","event_id":"az-ai-2","ts":"2026-12-23T10:01:00Z","app_id":"svc","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	e3 := `{"ashline":"event.v1","schema_version":"1","event_id":"az-msg-3","ts":"2026-12-23T10:02:00Z","app_id":"svc","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	e4 := `{"ashline":"event.v1","schema_version":"1","event_id":"az-aca-4","ts":"2026-12-23T10:03:00Z","app_id":"svc","provider":"openai","model":"gpt-4.1-mini","tokens_in":100,"tokens_out":20}`
	bad := `{"ashline":"event.v1","schema_version":"1","event_id":"az-bad","ts":"2026-12-23T10:04:00Z","app_id":"svc","provider":"openai","model":"gpt-4o","tokens_in":10,"tokens_out":5,"prompt":"TOP_SECRET"}`

	acaLine, err := json.Marshal(map[string]any{
		"category":   "ContainerAppConsoleLogs",
		"properties": map[string]string{"Log": e4},
	})
	if err != nil {
		t.Fatalf("marshal aca line: %v", err)
	}

	lines := []string{
		`{"category":"AppServiceConsoleLogs","resultDescription":` + quoteJSON(t, e1+"\n") + `}`,
		`{"ResultDescription":` + quoteJSON(t, e2) + `}`,
		`{"Message":` + quoteJSON(t, e3) + `}`,
		string(acaLine),
		`{"category":"AppServiceConsoleLogs","resultDescription":` + quoteJSON(t, bad) + `}`,
		`{"category":"AppServiceConsoleLogs","resultDescription":"INFO normal console line"}`,
	}

	var got []string
	stats, err := ScanEvents(strings.NewReader(strings.Join(lines, "\n")), func(ev Event) {
		got = append(got, ev.EventID)
	})
	if err != nil {
		t.Fatalf("ScanEvents error: %v", err)
	}
	if len(got) != 4 || stats.SkippedLines != 1 || stats.IgnoredLines != 1 {
		t.Fatalf("expected 4 valid, 1 skipped, 1 ignored; got ids=%v stats=%+v", got, stats)
	}
}

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}
