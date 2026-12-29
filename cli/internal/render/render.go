// Package render formats Ashline analysis reports as ASCII tables or JSON.
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
)

// Format selects the output format for `ashline analyze`.
type Format string

const (
	FormatTable Format = "table"
	FormatJSON  Format = "json"
	FormatFocus Format = "focus"
)

// ParseFormat validates and parses the --format flag value.
func ParseFormat(s string) (Format, error) {
	switch Format(s) {
	case FormatTable, FormatJSON, FormatFocus:
		return Format(s), nil
	default:
		return "", fmt.Errorf("invalid --format value %q (must be table, json, or focus)", s)
	}
}

// Write renders report to w in the selected format without ANSI colors.
// FormatFocus requires per-event granularity and must be rendered via internal/focus.
func Write(w io.Writer, report analyze.Report, format Format) error {
	return WriteWithOptions(w, report, format, Options{Color: ColorNever})
}

// WriteWithOptions renders report to w in the selected format with optional rendering settings.
// FormatJSON and FormatFocus never emit ANSI escape sequences even when ColorAlways is set.
func WriteWithOptions(w io.Writer, report analyze.Report, format Format, opts Options) error {
	switch format {
	case FormatJSON:
		return writeJSON(w, report)
	case FormatTable:
		return writeTable(w, report, newPalette(resolveColor(w, opts.Color, os.Getenv)))
	case FormatFocus:
		return fmt.Errorf("format %q requires event-level input and must be rendered via focus.WriteCSV", format)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}
}

func writeJSON(w io.Writer, report analyze.Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func writeTable(w io.Writer, report analyze.Report, p palette) error {
	if report.Totals.Calls == 0 {
		if _, err := fmt.Fprintf(w, "No valid usage events found in %s.\n", report.Source); err != nil {
			return err
		}
		if report.SkippedLines > 0 {
			if _, err := fmt.Fprintf(w, "Skipped: %s\n", formatSkipped(report.SkippedLines)); err != nil {
				return err
			}
		}
		return nil
	}

	var b strings.Builder

	// Header metadata.
	timeRange := formatTimeRange(report.TimeStart, report.TimeEnd)
	fmt.Fprintf(&b, "%s\n", p.dim(fmt.Sprintf("Ashline Cost Attribution  |  %s", timeRange)))
	fmt.Fprintf(&b, "%s\n", p.dim(fmt.Sprintf("Source: %s  |  Grouped by: %s  |  Currency: %s",
		report.Source, report.GroupBy, report.Currency)))
	if report.Intel != nil {
		fmt.Fprintf(&b, "%s\n", p.dim(fmt.Sprintf("Intel: %s (%s)", report.Intel.PackVersion, report.Intel.Source)))
	}
	b.WriteByte('\n')

	// Column headers and row rendering.
	headers, rows, totalCells, aligns := buildTableCells(report)
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = len(h)
	}
	for _, row := range rows {
		for i, c := range row {
			if len(c) > widths[i] {
				widths[i] = len(c)
			}
		}
	}
	for i, c := range totalCells {
		if len(c) > widths[i] {
			widths[i] = len(c)
		}
	}

	// Render header line.
	headerLine := formatTableRow(headers, widths, aligns)
	b.WriteString(p.bold(headerLine))
	b.WriteByte('\n')

	sep := strings.Repeat("-", len(headerLine))
	b.WriteString(p.dim(sep))
	b.WriteByte('\n')

	for _, row := range rows {
		line := formatTableRow(row, widths, aligns)
		if strings.Contains(line, "(unattributed)") {
			line = p.amber(line)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}

	b.WriteString(p.dim(sep))
	b.WriteByte('\n')
	b.WriteString(p.bold(formatTableRow(totalCells, widths, aligns)))
	b.WriteByte('\n')

	// Summary section.
	b.WriteString("\n" + p.bold("Summary") + "\n")
	outcomeSummary := fmt.Sprintf("errors: %s, timeouts: %s",
		formatInt(report.Totals.Errors), formatInt(report.Totals.Timeouts))
	if report.Totals.Cancelled > 0 {
		outcomeSummary += fmt.Sprintf(", cancelled: %s", formatInt(report.Totals.Cancelled))
	}
	if report.Totals.Errors > 0 || report.Totals.Timeouts > 0 {
		outcomeSummary = p.red(outcomeSummary)
	}

	unattrStr := formatUnattributed(report)
	fmt.Fprintf(&b, "  Calls: %s (%s)  |  Unattributed: %s\n",
		formatInt(report.Totals.Calls), outcomeSummary, unattrStr)

	if report.SkippedLines > 0 {
		fmt.Fprintf(&b, "  Skipped: %s\n", formatSkipped(report.SkippedLines))
	}
	if report.DuplicatesSkipped > 0 {
		fmt.Fprintf(&b, "  Duplicates skipped: %s\n", formatInt(int64(report.DuplicatesSkipped)))
	}
	if len(report.UnpricedModels) > 0 {
		fmt.Fprintf(&b, "  Unpriced models: %s\n", strings.Join(report.UnpricedModels, ", "))
	}

	// Deterministic Tier 1 / Tier 2 recommendations rendered as flat tables.
	if len(report.Recommendations) == 0 {
		b.WriteString("\n" + p.cyan("Recommendations") + "\n")
		b.WriteString("  No optimization opportunities detected in this dataset.\n")
	} else {
		var tier1, tier2 []recommend.Recommendation
		for _, rec := range report.Recommendations {
			if rec.Tier == 1 {
				tier1 = append(tier1, rec)
			} else {
				tier2 = append(tier2, rec)
			}
		}
		writeRecTable := func(heading string, items []recommend.Recommendation, tierColor func(string) string) {
			if len(items) == 0 {
				return
			}
			type recRow struct {
				feature       string
				code          string
				action        string
				plainAction   string
				plainImpact   string
				coloredImpact string
			}
			rows := make([]recRow, 0, len(items))
			wFeat := utf8.RuneCountInString("FEATURE")
			wAct := utf8.RuneCountInString("ACTION")
			wImp := utf8.RuneCountInString("EST. SAVINGS")
			for _, rec := range items {
				feat := recommendationFeature(rec)
				action := recommendationAction(rec)
				plainAct := action
				if rec.RuleCode != "" {
					plainAct = fmt.Sprintf("[%s] %s", rec.RuleCode, action)
				}
				plainImp, coloredImp := recommendationImpact(rec, report.Totals.EstCostUSD, tierColor, p)
				if n := utf8.RuneCountInString(feat); n > wFeat {
					wFeat = n
				}
				if n := utf8.RuneCountInString(plainAct); n > wAct {
					wAct = n
				}
				if n := utf8.RuneCountInString(plainImp); n > wImp {
					wImp = n
				}
				rows = append(rows, recRow{
					feature:       feat,
					code:          rec.RuleCode,
					action:        action,
					plainAction:   plainAct,
					plainImpact:   plainImp,
					coloredImpact: coloredImp,
				})
			}

			fmt.Fprintf(&b, "\n%s\n", tierColor(heading))
			headerLine := "FEATURE" + strings.Repeat(" ", wFeat-utf8.RuneCountInString("FEATURE")) +
				"  " + "ACTION" + strings.Repeat(" ", wAct-utf8.RuneCountInString("ACTION")) +
				"  " + strings.Repeat(" ", wImp-utf8.RuneCountInString("EST. SAVINGS")) + "EST. SAVINGS"
			b.WriteString(p.bold(headerLine) + "\n")
			b.WriteString(p.dim(strings.Repeat("-", wFeat+2+wAct+2+wImp)) + "\n")
			for _, row := range rows {
				featCell := row.feature
				if row.feature == "(unattributed)" {
					featCell = p.amber(row.feature)
				}
				featCell += strings.Repeat(" ", wFeat-utf8.RuneCountInString(row.feature))

				var actCell string
				if row.code != "" {
					actCell = tierColor("["+row.code+"]") + " " + row.action
				} else {
					actCell = row.action
				}
				actCell += strings.Repeat(" ", wAct-utf8.RuneCountInString(row.plainAction))

				impCell := strings.Repeat(" ", wImp-utf8.RuneCountInString(row.plainImpact)) + row.coloredImpact
				b.WriteString(featCell + "  " + actCell + "  " + impCell + "\n")
			}
		}
		writeRecTable("Tier 1 recommendations (safe quick wins)", tier1, p.green)
		writeRecTable("Tier 2 recommendations (verify quality first)", tier2, p.amber)
		fmt.Fprintf(&b, "\n%s\n", p.dim("Tip: use --format json for full details · --ignore ASH105,ASH201 to hide rules"))
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func recommendationFeature(rec recommend.Recommendation) string {
	if feat, _, ok := strings.Cut(rec.Scope, " / "); ok && feat != "" {
		return feat
	}
	if rec.Scope != "" {
		return rec.Scope
	}
	return "-"
}

func recommendationAction(rec recommend.Recommendation) string {
	title := strings.TrimSpace(rec.Title)
	for _, suffix := range []string{
		" (lossless upgrade)",
		" (same-price upgrade)",
		" (verify quality first)",
	} {
		title = strings.TrimSuffix(title, suffix)
	}
	if strings.HasPrefix(title, "Candidate: ") {
		title = strings.TrimPrefix(title, "Candidate: ")
		r, size := utf8.DecodeRuneInString(title)
		if size > 0 {
			title = string(unicode.ToUpper(r)) + title[size:]
		}
	}
	if feat, model, ok := strings.Cut(rec.Scope, " / "); ok && feat != "" && model != "" {
		title = strings.ReplaceAll(title, " for "+rec.Scope, " ("+model+")")
		title = strings.ReplaceAll(title, " on "+rec.Scope, " ("+model+")")
	}
	return title
}

func recommendationImpact(rec recommend.Recommendation, totalCostUSD *float64, tierColor func(string) string, p palette) (plain, colored string) {
	if rec.EstSavingsUSD != nil {
		amount := "-" + formatCost(rec.EstSavingsUSD)
		if totalCostUSD != nil && *totalCostUSD > 0 {
			pct := (*rec.EstSavingsUSD / *totalCostUSD) * 100
			plain = fmt.Sprintf("%s (-%.1f%%)", amount, pct)
		} else {
			plain = amount
		}
		return plain, tierColor(plain)
	}
	switch rec.RuleID {
	case recommend.RuleDeprecatedModel:
		plain = "Deprecated"
		return plain, p.amber(plain)
	case recommend.RuleExcessiveRetries:
		plain = "Reliability"
		return plain, p.red(plain)
	case recommend.RuleOverthinkingEffort:
		plain = "Thinking effort"
		return plain, p.amber(plain)
	case recommend.RuleLosslessUpgrade:
		plain = "Same price"
		return plain, p.green(plain)
	default:
		plain = "-"
		return plain, p.dim(plain)
	}
}

func buildTableCells(report analyze.Report) (headers []string, rows [][]string, totals []string, rightAlign []bool) {
	dims := report.GroupBy.Dimensions()
	for _, d := range dims {
		switch d {
		case "feature":
			headers = append(headers, "FEATURE")
			rightAlign = append(rightAlign, false)
		case "model":
			headers = append(headers, "MODEL", "PROVIDER")
			rightAlign = append(rightAlign, false, false)
		case "app_id":
			headers = append(headers, "APP_ID")
			rightAlign = append(rightAlign, false)
		case "team":
			headers = append(headers, "TEAM")
			rightAlign = append(rightAlign, false)
		case "env":
			headers = append(headers, "ENV")
			rightAlign = append(rightAlign, false)
		}
	}

	dimColCount := len(headers)
	headers = append(headers, "CALLS", "TOKENS (IN/OUT)", "CACHED", "EST. COST", "SHARE")
	rightAlign = append(rightAlign, true, true, true, true, true)

	for _, r := range report.Rows {
		row := make([]string, 0, len(headers))
		for _, d := range dims {
			switch d {
			case "feature":
				row = append(row, r.Feature)
			case "model":
				row = append(row, r.Model, r.Provider)
			case "app_id":
				row = append(row, r.AppID)
			case "team":
				row = append(row, r.Team)
			case "env":
				row = append(row, r.Env)
			}
		}
		row = append(row,
			formatInt(r.Calls),
			formatTokenPair(r.TokensIn, r.TokensOut),
			formatCachedPct(r.CachedPct),
			formatCost(r.EstCostUSD),
			formatShare(r.SharePct),
		)
		rows = append(rows, row)
	}

	totals = make([]string, 0, len(headers))
	for i := 0; i < dimColCount; i++ {
		if i == 0 {
			totals = append(totals, "TOTAL")
		} else {
			totals = append(totals, "")
		}
	}
	totals = append(totals,
		formatInt(report.Totals.Calls),
		formatTokenPair(report.Totals.TokensIn, report.Totals.TokensOut),
		formatCachedPct(report.Totals.CachedPct),
		formatCost(report.Totals.EstCostUSD),
		formatTotalShare(report),
	)
	return headers, rows, totals, rightAlign
}

func formatTableRow(cells []string, widths []int, rightAlign []bool) string {
	var b strings.Builder
	for i, c := range cells {
		if i > 0 {
			b.WriteString("   ")
		}
		pad := widths[i] - len(c)
		if rightAlign[i] {
			if pad > 0 {
				b.WriteString(strings.Repeat(" ", pad))
			}
			b.WriteString(c)
		} else {
			b.WriteString(c)
			if i < len(cells)-1 && pad > 0 {
				b.WriteString(strings.Repeat(" ", pad))
			}
		}
	}
	return b.String()
}

func formatTimeRange(start, end *time.Time) string {
	if start == nil || end == nil {
		return "n/a"
	}
	const layout = "2006-01-02 15:04Z"
	return fmt.Sprintf("%s .. %s", start.UTC().Format(layout), end.UTC().Format(layout))
}

func formatInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var parts []string
	for len(s) > 3 {
		parts = append(parts, s[len(s)-3:])
		s = s[:len(s)-3]
	}
	parts = append(parts, s)
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	for i := len(parts) - 1; i >= 0; i-- {
		b.WriteString(parts[i])
		if i > 0 {
			b.WriteByte(',')
		}
	}
	return b.String()
}

func formatTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000.0)
	case n >= 1_000:
		return fmt.Sprintf("%.2fK", float64(n)/1_000.0)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func formatTokenPair(in, out int64) string {
	return fmt.Sprintf("%s / %s", formatTokens(in), formatTokens(out))
}

func formatCachedPct(p float64) string {
	return fmt.Sprintf("%.0f%%", math.Round(p))
}

func formatCost(cost *float64) string {
	if cost == nil {
		return "n/a"
	}
	v := *cost
	if v > 0 && v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func formatShare(share *float64) string {
	if share == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", *share)
}

func formatTotalShare(report analyze.Report) string {
	if report.Totals.UnpricedCalls > 0 || report.Totals.EstCostUSD == nil || *report.Totals.EstCostUSD <= 0 {
		return "n/a"
	}
	return "100.0%"
}

func formatUnattributed(report analyze.Report) string {
	u := report.Unattributed
	if u.Calls == 0 {
		return "0.0% ($0.00)"
	}
	if u.CostPct != nil && u.EstCostUSD != nil {
		return fmt.Sprintf("%.1f%% (%s)", *u.CostPct, formatCost(u.EstCostUSD))
	}
	return fmt.Sprintf("%.1f%% (%s)", u.CallPct, formatCost(u.EstCostUSD))
}

func formatSkipped(n int) string {
	if n == 1 {
		return "1 invalid line"
	}
	return fmt.Sprintf("%s invalid lines", formatInt(int64(n)))
}
