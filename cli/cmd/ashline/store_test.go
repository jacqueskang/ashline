package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
)

func makeEventLine(id, ts, feature string) string {
	return `{"schema_version":"1","event_id":"` + id + `","ts":"` + ts + `","app_id":"app","provider":"openai","model":"gpt-4.1-mini","tokens_in":1000,"tokens_out":200,"feature":"` + feature + `"}` + "\n"
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func TestCLI_AnalyzeDirectoryAndSince(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "events.jsonl", makeEventLine("legacy", "2026-12-22T10:00:00Z", "legacy-feat"))
	writeFile(t, dir, "events-2026-12-10.jsonl", makeEventLine("old", "2026-12-10T10:00:00Z", "old-feat"))
	writeFile(t, dir, "events-2026-12-20.jsonl", makeEventLine("mid", "2026-12-20T12:00:00Z", "mid-feat"))
	writeFile(t, dir, "events-2026-12-23.jsonl", makeEventLine("new", "2026-12-23T08:00:00Z", "new-feat"))
	writeFile(t, dir, "notes.txt", "not jsonl\n")

	// Full directory scan ignores unrelated notes.txt and reads legacy + all daily files.
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", dir, "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze dir exit=%d stderr=%s", code, stderr.String())
	}
	var rep analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if rep.Totals.Calls != 4 {
		t.Fatalf("expected 4 calls across dir, got %d", rep.Totals.Calls)
	}

	// --since 2026-12-20 filters out 2026-12-10.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", dir, "--since", "2026-12-20", "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze --since exit=%d stderr=%s", code, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode filtered report: %v", err)
	}
	if rep.Totals.Calls != 3 {
		t.Fatalf("expected 3 calls with --since 2026-12-20, got %d", rep.Totals.Calls)
	}

	// Default path (no positional arg) scans .ashline/ directory in cwd.
	prevWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	tmpRoot := t.TempDir()
	ashDir := filepath.Join(tmpRoot, ".ashline")
	if err := os.MkdirAll(ashDir, 0o755); err != nil {
		t.Fatalf("mkdir .ashline: %v", err)
	}
	writeFile(t, ashDir, "events-2026-12-23.jsonl", makeEventLine("cwd1", "2026-12-23T09:00:00Z", "cwd-feat"))
	if err := os.Chdir(tmpRoot); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevWD) })

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"analyze", "--format", "json", "--offline"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("analyze default cwd dir exit=%d stderr=%s", code, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode cwd report: %v", err)
	}
	if rep.Totals.Calls != 1 {
		t.Fatalf("expected 1 call from default .ashline/, got %d", rep.Totals.Calls)
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	d7, err := parseSince("7d", now)
	if err != nil || !d7.Equal(now.Add(-7*24*time.Hour)) {
		t.Fatalf("parseSince(7d) = (%v, %v)", d7, err)
	}
	h24, err := parseSince("24h", now)
	if err != nil || !h24.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("parseSince(24h) = (%v, %v)", h24, err)
	}
	iso, err := parseSince("2026-12-20", now)
	if err != nil || !iso.Equal(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("parseSince(2026-12-20) = (%v, %v)", iso, err)
	}
	if _, err := parseSince("0d", now); err == nil {
		t.Fatalf("expected error for 0d")
	}
	if _, err := parseSince("bogus", now); err == nil {
		t.Fatalf("expected error for bogus")
	}
}

func TestCLI_SinceExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	for _, badArgs := range [][]string{
		{"analyze", "--since", "bad", "--offline"},
		{"analyze", "--since"},
	} {
		stdout.Reset()
		stderr.Reset()
		if got := run(badArgs, nil, &stdout, &stderr); got != 2 {
			t.Errorf("run(%v) exit=%d, want 2 (stderr=%q)", badArgs, got, stderr.String())
		}
	}
}
