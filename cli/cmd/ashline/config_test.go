package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
)

func TestCLI_ConfigAutoLoadAndPrecedence(t *testing.T) {
	tmpDir := t.TempDir()
	prevWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevWD) })

	// Write a third-party OpenLLMetry OTLP file with 12 gpt-4o calls (triggers ASH101).
	var spans []string
	for i := 0; i < 12; i++ {
		spans = append(spans, `{"traceId":"t`+string(rune('a'+i))+`","spanId":"s1","endTimeUnixNano":"1766484000000000000","attributes":[{"key":"gen_ai.system","value":{"stringValue":"openai"}},{"key":"gen_ai.request.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.prompt_tokens","value":{"intValue":2000}},{"key":"gen_ai.usage.completion_tokens","value":{"intValue":200}},{"key":"gen_ai.agent.name","value":{"stringValue":"triage"}}]}`)
	}
	otlp := `{"resourceSpans":[{"scopeSpans":[{"scope":{"name":"openllmetry"},"spans":[` + strings.Join(spans, ",") + `]}]}]}` + "\n"
	eventsPath := filepath.Join(tmpDir, "otel.json")
	if err := os.WriteFile(eventsPath, []byte(otlp), 0o600); err != nil {
		t.Fatalf("write otel.json: %v", err)
	}

	// Auto-loaded ./ashline.toml sets offline and ignores ASH101.
	tomlCfg := `
# Project defaults
ignore = ["ASH101"]
exclude_providers = ["deepseek", "xai"]
offline = true
`
	if err := os.WriteFile(filepath.Join(tmpDir, "ashline.toml"), []byte(tomlCfg), 0o600); err != nil {
		t.Fatalf("write ashline.toml: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", eventsPath, "--by", "agent", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("auto-config analyze exit=%d stderr=%s", code, stderr.String())
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Totals.Calls != 12 {
		t.Fatalf("expected 12 calls from OTLP, got %d", rep.Totals.Calls)
	}
	if len(rep.Rows) != 1 || rep.Rows[0].Agent != "triage" {
		t.Fatalf("expected agent=triage from standard span attribute, got %+v", rep.Rows)
	}
	for _, r := range rep.Recommendations {
		if r.RuleCode == "ASH101" {
			t.Fatalf("expected ASH101 to be suppressed by ashline.toml ignore list")
		}
	}

	// Explicit --ignore "" overrides config ignore list, bringing ASH101 back.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", eventsPath, "--ignore", "", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("override --ignore exit=%d stderr=%s", code, stderr.String())
	}
	rep = analyze.Report{}
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	foundASH101 := false
	for _, r := range rep.Recommendations {
		if r.RuleCode == "ASH101" {
			foundASH101 = true
			break
		}
	}
	if !foundASH101 {
		t.Fatalf("expected --ignore \"\" to override ashline.toml and re-enable ASH101")
	}
}

func TestCLI_ConfigErrors(t *testing.T) {
	dir := t.TempDir()

	// Explicit missing --config fails with exit code 2.
	var stdout, stderr bytes.Buffer
	if got := run([]string{"analyze", "-", "--config", filepath.Join(dir, "missing.toml")}, nil, &stdout, &stderr); got != 2 {
		t.Fatalf("missing --config exit=%d, want 2", got)
	}

	// Unknown TOML key fails with exit code 2.
	badKeyPath := filepath.Join(dir, "bad-key.toml")
	if err := os.WriteFile(badKeyPath, []byte("bogus_key = true\n"), 0o600); err != nil {
		t.Fatalf("write bad-key.toml: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if got := run([]string{"analyze", "-", "--config", badKeyPath}, nil, &stdout, &stderr); got != 2 {
		t.Fatalf("unknown key exit=%d, want 2 (stderr=%s)", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "bogus_key") {
		t.Fatalf("expected unknown key name in stderr, got: %s", stderr.String())
	}
	retiredKeyPath := writeFile(t, dir, "retired-key.toml", "otel_feature_attr = \"app.feature\"\n")
	stdout.Reset()
	stderr.Reset()
	if got := run([]string{"analyze", "-", "--config", retiredKeyPath}, nil, &stdout, &stderr); got != 2 ||
		!strings.Contains(stderr.String(), "otel_feature_attr") {
		t.Fatalf("expected removed feature mapping to be rejected, exit=%d stderr=%q", got, stderr.String())
	}

	invalidFallback := writeFile(t, dir, "invalid-fallback.toml", `provider_fallback = "azure,openai"`)
	stdout.Reset()
	stderr.Reset()
	if got := run([]string{"analyze", "-", "--config", invalidFallback}, nil, &stdout, &stderr); got != 2 ||
		!strings.Contains(stderr.String(), "provider_fallback in ashline.toml requires one provider ID") {
		t.Fatalf("expected invalid fallback to be rejected, exit=%d stderr=%q", got, stderr.String())
	}

	// Unknown rule code inside config fails with exit code 2.
	badRulePath := filepath.Join(dir, "bad-rule.toml")
	if err := os.WriteFile(badRulePath, []byte("ignore = [\"ASH999\"]\n"), 0o600); err != nil {
		t.Fatalf("write bad-rule.toml: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if got := run([]string{"analyze", "-", "--config", badRulePath}, nil, &stdout, &stderr); got != 2 {
		t.Fatalf("unknown rule in config exit=%d, want 2 (stderr=%s)", got, stderr.String())
	}
}
