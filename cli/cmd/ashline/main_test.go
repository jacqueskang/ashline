package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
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
	validPath := filepath.Join("..", "..", "..", "schema", "examples", "valid.jsonl")
	invalidPath := filepath.Join("..", "..", "..", "schema", "examples", "invalid.jsonl")

	// valid.jsonl with table format, path before flags.
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", validPath, "--by", "feature", "--format", "table"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze valid.jsonl exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "(unattributed)") || !strings.Contains(stdout.String(), "rag-answer") {
		t.Fatalf("unexpected table output:\n%s", stdout.String())
	}

	// valid.jsonl with flags before path and json format.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "--by", "model", "--format", "json", validPath}, nil, &stdout, &stderr)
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
	code = run([]string{"analyze", invalidPath, "--format", "json"}, nil, &stdout, &stderr)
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
	code := run([]string{"analyze", "-", "--by", "feature,model", "--format", "table"}, strings.NewReader(line), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("stdin exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Source: stdin") || !strings.Contains(stdout.String(), "gpt-4.1-mini") {
		t.Fatalf("unexpected stdin table output:\n%s", stdout.String())
	}

	// Empty stdin returns exit code 0 with friendly message.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "-"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("empty stdin exit=%d want 0 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "No valid usage events found in stdin.") {
		t.Fatalf("unexpected empty output:\n%s", stdout.String())
	}
}

func TestCLI_ExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer

	// Missing file -> exit 1.
	code := run([]string{"analyze", "/nonexistent/ashline-missing-file.jsonl"}, nil, &stdout, &stderr)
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
		{"analyze", "--by"},
		{"analyze", "a.jsonl", "b.jsonl"},
	} {
		stdout.Reset()
		stderr.Reset()
		if got := run(badArgs, nil, &stdout, &stderr); got != 2 {
			t.Errorf("run(%v) exit=%d, want 2 (stderr=%q)", badArgs, got, stderr.String())
		}
	}
}
