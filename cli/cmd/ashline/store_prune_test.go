package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

func TestCLI_PruneKeepDryRunAndBefore(t *testing.T) {
	dir := t.TempDir()
	now := func() time.Time { return time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC) }

	old1 := writeFile(t, dir, "events-2026-12-10.jsonl", makeEventLine("1", "2026-12-10T10:00:00Z", "f"))
	old2 := writeFile(t, dir, "events-2026-12-16.jsonl", makeEventLine("2", "2026-12-16T10:00:00Z", "f"))
	keepEdge := writeFile(t, dir, "events-2026-12-17.jsonl", makeEventLine("3", "2026-12-17T10:00:00Z", "f"))
	keepToday := writeFile(t, dir, "events-2026-12-23.jsonl", makeEventLine("4", "2026-12-23T10:00:00Z", "f"))
	legacy := writeFile(t, dir, "events.jsonl", makeEventLine("5", "2026-01-01T10:00:00Z", "f"))
	unrelated := writeFile(t, dir, "notes.txt", "keep me\n")

	// Dry run must not delete anything.
	var stdout, stderr bytes.Buffer
	code := runPrune([]string{dir, "--keep", "7d", "--dry-run"}, &stdout, &stderr, now)
	if code != 0 {
		t.Fatalf("prune dry-run exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "would remove 2 file(s)") || !strings.Contains(stdout.String(), "events-2026-12-16.jsonl") {
		t.Fatalf("unexpected dry-run output:\n%s", stdout.String())
	}
	for _, p := range []string{old1, old2, keepEdge, keepToday, legacy, unrelated} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("dry-run should keep %s: %v", p, err)
		}
	}

	// Real prune deletes only expired daily files.
	stdout.Reset()
	stderr.Reset()
	code = runPrune([]string{"--keep", "7d", dir}, &stdout, &stderr, now)
	if code != 0 {
		t.Fatalf("prune exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Pruned 2 file(s)") || !strings.Contains(stdout.String(), "events.jsonl is preserved") {
		t.Fatalf("unexpected prune output:\n%s", stdout.String())
	}
	for _, p := range []string{old1, old2} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted", p)
		}
	}
	for _, p := range []string{keepEdge, keepToday, legacy, unrelated} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected %s to be preserved: %v", p, err)
		}
	}

	// --before removes events-2026-12-17.jsonl and leaves 2026-12-23.jsonl intact.
	stdout.Reset()
	stderr.Reset()
	code = runPrune([]string{dir, "--before", "2026-12-20"}, &stdout, &stderr, now)
	if code != 0 {
		t.Fatalf("prune --before exit=%d stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(keepEdge); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted by --before", keepEdge)
	}
	if _, err := os.Stat(keepToday); err != nil {
		t.Fatalf("expected %s to be preserved", keepToday)
	}
}

func TestCLI_PruneAndSinceExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	for _, badArgs := range [][]string{
		{"prune"},
		{"prune", "--keep", "7d", "--before", "2026-12-20"},
		{"prune", "--keep", "0d"},
		{"prune", "--before", "not-a-date"},
		{"prune", "--keep", "7d", "a", "b"},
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
