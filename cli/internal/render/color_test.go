package render

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
)

var ansiRegexp = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiRegexp.ReplaceAllString(s, "")
}

func TestParseColorMode(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want ColorMode
	}{
		{"auto", ColorAuto},
		{"always", ColorAlways},
		{"never", ColorNever},
	} {
		got, err := ParseColorMode(tc.in)
		if err != nil {
			t.Fatalf("ParseColorMode(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseColorMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if _, err := ParseColorMode("invalid"); err == nil {
		t.Fatalf("expected error for invalid color mode")
	}
	if _, err := ParseColorMode(""); err == nil {
		t.Fatalf("expected error for empty color mode")
	}
}

func TestResolveColor(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	var buf bytes.Buffer
	tests := []struct {
		name string
		mode ColorMode
		env  map[string]string
		want bool
	}{
		{"always overrides NO_COLOR", ColorAlways, map[string]string{"NO_COLOR": "1"}, true},
		{"never overrides CLICOLOR_FORCE", ColorNever, map[string]string{"CLICOLOR_FORCE": "1"}, false},
		{"auto non-TTY buffer is off", ColorAuto, nil, false},
		{"auto NO_COLOR=1 is off", ColorAuto, map[string]string{"NO_COLOR": "1", "CLICOLOR_FORCE": "1"}, false},
		{"auto CLICOLOR_FORCE=1 enables on non-TTY", ColorAuto, map[string]string{"CLICOLOR_FORCE": "1"}, true},
		{"auto CLICOLOR_FORCE=0 stays off on non-TTY", ColorAuto, map[string]string{"CLICOLOR_FORCE": "0"}, false},
		{"auto TERM=dumb is off", ColorAuto, map[string]string{"TERM": "dumb"}, false},
		{"empty mode behaves like auto", "", map[string]string{"CLICOLOR_FORCE": "1"}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveColor(&buf, tc.mode, env(tc.env)); got != tc.want {
				t.Errorf("resolveColor(%q, %v) = %v, want %v", tc.mode, tc.env, got, tc.want)
			}
		})
	}
}

func TestWriteTable_ColorNeverAndAlways(t *testing.T) {
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var events []event.Event
	for i := 0; i < 12; i++ {
		events = append(events, event.Event{
			EventID:       "r",
			TS:            ts,
			AppID:         "bot",
			Provider:      "openai",
			Model:         "gpt-4o",
			TokensIn:      2000,
			TokensOut:     150,
			TokensCached:  int64Ptr(0),
			Feature:       strPtr("support-reply"),
			OutcomeStatus: strPtr("success"),
		})
	}
	events = append(events,
		event.Event{
			EventID:       "u1",
			TS:            ts,
			AppID:         "bot",
			Provider:      "openai",
			Model:         "gpt-4.1-mini",
			TokensIn:      5000,
			TokensOut:     500,
			OutcomeStatus: strPtr("error"),
		},
		event.Event{
			EventID:       "u2",
			TS:            ts,
			AppID:         "bot",
			Provider:      "openai",
			Model:         "gpt-4.1-mini",
			TokensIn:      3000,
			TokensOut:     300,
			OutcomeStatus: strPtr("timeout"),
		},
	)
	rep := analyze.Run("events.jsonl", events, 0, analyze.GroupByFeature)

	var plainBuf, colorBuf bytes.Buffer
	if err := WriteWithOptions(&plainBuf, rep, FormatTable, Options{Color: ColorNever}); err != nil {
		t.Fatalf("WriteWithOptions(never) error: %v", err)
	}
	if err := WriteWithOptions(&colorBuf, rep, FormatTable, Options{Color: ColorAlways}); err != nil {
		t.Fatalf("WriteWithOptions(always) error: %v", err)
	}

	plain := plainBuf.String()
	colored := colorBuf.String()

	if strings.Contains(plain, "\x1b[") {
		t.Fatalf("ColorNever output must not contain ANSI escapes:\n%q", plain)
	}
	if stripped := stripANSI(colored); stripped != plain {
		t.Fatalf("stripped ColorAlways output differs from ColorNever:\n--- stripped ---\n%s\n--- plain ---\n%s", stripped, plain)
	}

	// Verify key semantic color markers.
	for _, tc := range []struct {
		label string
		want  string
	}{
		{"header bold", ansiBold + "FEATURE"},
		{"total bold", ansiBold + "TOTAL"},
		{"unattributed amber row", ansiAmber + "(unattributed)"},
		{"errors/timeouts red", ansiRed + "errors: 1, timeouts: 1" + ansiReset},
		{"recommendations cyan", ansiCyan + "Recommendations" + ansiReset},
		{"safe quick wins green", ansiGreen + "Safe quick wins (no quality loss)" + ansiReset},
		{"tier 1 code green", ansiGreen + "ASH101" + ansiReset},
		{"worth testing amber", ansiAmber + "Worth testing (verify quality first)" + ansiReset},
		{"tier 2 code amber", ansiAmber + "ASH201" + ansiReset},
	} {
		if !strings.Contains(colored, tc.want) {
			t.Errorf("ColorAlways output missing %s (%q)\n---\n%q", tc.label, tc.want, colored)
		}
	}

	// Verify Tier 1 and Tier 2 savings tags match their tier colors.
	if !strings.Contains(colored, ansiGreen+"(est. save ") {
		t.Errorf("ColorAlways output missing green Tier 1 savings tag:\n%q", colored)
	}
	if !strings.Contains(colored, ansiAmber+"(est. save ") {
		t.Errorf("ColorAlways output missing amber Tier 2 savings tag:\n%q", colored)
	}

	// Verify excessive_retries detail highlights failure stats prefix in red.
	rep.Recommendations = append(rep.Recommendations, recommend.Recommendation{
		Tier:   1,
		RuleID: recommend.RuleExcessiveRetries,
		Scope:  "refund-triage / gpt-4o",
		Title:  "Investigate excessive retries or failures on refund-triage / gpt-4o",
		Detail: "8 failed calls (8.7%) and 16 retries (12.7% retries per call) across 92 calls; token-priced failed calls (8) cost an estimated $24.00; check 429 backoff, timeout settings, and model capacity",
	})
	plainBuf.Reset()
	colorBuf.Reset()
	if err := WriteWithOptions(&plainBuf, rep, FormatTable, Options{Color: ColorNever}); err != nil {
		t.Fatalf("WriteWithOptions(never, retry) error: %v", err)
	}
	if err := WriteWithOptions(&colorBuf, rep, FormatTable, Options{Color: ColorAlways}); err != nil {
		t.Fatalf("WriteWithOptions(always, retry) error: %v", err)
	}
	if stripped := stripANSI(colorBuf.String()); stripped != plainBuf.String() {
		t.Fatalf("stripped retry ColorAlways output differs from ColorNever")
	}
	wantRedPrefix := ansiRed + "8 failed calls (8.7%) and 16 retries (12.7% retries per call) across 92 calls" + ansiReset + "; token-priced failed calls"
	if !strings.Contains(colorBuf.String(), wantRedPrefix) {
		t.Errorf("ColorAlways output missing red excessive_retries prefix (%q)\n---\n%q", wantRedPrefix, colorBuf.String())
	}
}

func TestWriteJSON_ColorAlwaysIgnored(t *testing.T) {
	var buf bytes.Buffer
	rep := sampleReport(analyze.GroupByFeature, 0, false)
	if err := WriteWithOptions(&buf, rep, FormatJSON, Options{Color: ColorAlways}); err != nil {
		t.Fatalf("WriteWithOptions(json, always) error: %v", err)
	}
	if strings.Contains(buf.String(), "\x1b[") {
		t.Fatalf("JSON output must never contain ANSI escapes:\n%q", buf.String())
	}
	var decoded analyze.Report
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json output: %v", err)
	}
}
