// Package render formats Ashline analysis reports as ASCII tables or JSON.
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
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

	// Share dimension columns and widths between the cost and recommendation tables.
	dimensions := report.GroupBy.Dimensions()
	columns := groupColumns(dimensions)
	headers, rows, totalCells, aligns := buildTableCells(report, columns)
	widths := make([]int, len(headers))
	widenColumns(widths, headers)
	for _, row := range rows {
		widenColumns(widths, row)
	}
	widenColumns(widths, totalCells)

	// Render header line.
	headerLine := formatTableRow(headers, widths, aligns)
	b.WriteString(p.bold(headerLine))
	b.WriteByte('\n')

	sep := strings.Repeat("-", utf8.RuneCountInString(headerLine))
	b.WriteString(p.dim(sep))
	b.WriteByte('\n')

	for _, row := range rows {
		line := formatTableRow(row, widths, aligns)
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

	fmt.Fprintf(&b, "  Calls: %s (%s)\n",
		formatInt(report.Totals.Calls), outcomeSummary)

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
		groupWidths := widths[:len(columns)]
		recommendationColumns := columns
		if !slices.Contains(dimensions, "model") {
			recommendationColumns = append(recommendationColumns, groupColumns([]string{"model"})...)
		}
		writeRecommendationTable(&b, "Tier 1 recommendations (safe quick wins)", tier1, recommendationColumns, groupWidths, report.Totals.EstCostUSD, p.green, p)
		writeRecommendationTable(&b, "Tier 2 recommendations (verify quality first)", tier2, recommendationColumns, groupWidths, report.Totals.EstCostUSD, p.amber, p)
		fmt.Fprintf(&b, "\n%s\n", p.dim("Tip: use --format json for full details · --ignore ASH105,ASH201 to hide rules"))
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeRecommendationTable(
	b *strings.Builder,
	heading string,
	items []recommend.Recommendation,
	columns []groupColumn,
	groupWidths []int,
	totalCostUSD *float64,
	tierColor func(string) string,
	p palette,
) {
	if len(items) == 0 {
		return
	}
	headers := append(groupHeaders(columns), "ACTION", "EST. SAVINGS")
	widths := make([]int, len(headers))
	copy(widths, groupWidths)
	aligns := append(make([]bool, len(columns)+1), true)
	widenColumns(widths, headers)

	type recommendationRow struct {
		cells  []string
		styled []string
	}
	rows := make([]recommendationRow, 0, len(items))
	for _, rec := range items {
		dimensions := analyze.Row{
			AppID:    rec.Attribution.AppID,
			Agent:    rec.Attribution.Agent,
			Env:      rec.Attribution.Env,
			Model:    rec.Model,
			Provider: rec.Provider,
		}
		action := recommendationAction(rec)
		plainAction, styledAction := action, action
		if rec.RuleCode != "" {
			code := "[" + rec.RuleCode + "]"
			plainAction = code + " " + action
			styledAction = tierColor(code) + " " + action
		}
		plainImpact, styledImpact := recommendationImpact(rec, totalCostUSD, tierColor, p)
		cells := append(groupCells(columns, dimensions), plainAction, plainImpact)
		styled := slices.Clone(cells)
		styled[len(columns)] = styledAction
		styled[len(columns)+1] = styledImpact
		widenColumns(widths, cells)
		rows = append(rows, recommendationRow{cells: cells, styled: styled})
	}

	fmt.Fprintf(b, "\n%s\n", tierColor(heading))
	headerLine := formatTableRow(headers, widths, aligns)
	b.WriteString(p.bold(headerLine) + "\n")
	b.WriteString(p.dim(strings.Repeat("-", utf8.RuneCountInString(headerLine))) + "\n")
	for _, row := range rows {
		b.WriteString(formatStyledTableRow(row.cells, row.styled, widths, aligns) + "\n")
	}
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
	if rec.Scope != "" {
		title = strings.TrimSuffix(title, " for "+rec.Scope)
		title = strings.TrimSuffix(title, " on "+rec.Scope)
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

type groupColumn struct {
	header string
	value  func(analyze.Row) string
}

func groupColumns(dimensions []string) []groupColumn {
	var columns []groupColumn
	for _, dim := range dimensions {
		switch dim {
		case "agent":
			columns = append(columns, groupColumn{"AGENT", func(r analyze.Row) string { return r.Agent }})
		case "model":
			columns = append(columns,
				groupColumn{"MODEL", func(r analyze.Row) string { return r.Model }},
				groupColumn{"PROVIDER", func(r analyze.Row) string { return r.Provider }},
			)
		case "app_id":
			columns = append(columns, groupColumn{"APP_ID", func(r analyze.Row) string { return r.AppID }})
		case "env":
			columns = append(columns, groupColumn{"ENV", func(r analyze.Row) string { return r.Env }})
		}
	}
	return columns
}

func groupHeaders(columns []groupColumn) []string {
	headers := make([]string, len(columns))
	for i, column := range columns {
		headers[i] = column.header
	}
	return headers
}

func groupCells(columns []groupColumn, row analyze.Row) []string {
	cells := make([]string, len(columns))
	for i, column := range columns {
		cells[i] = column.value(row)
	}
	return cells
}

func buildTableCells(report analyze.Report, columns []groupColumn) (headers []string, rows [][]string, totals []string, rightAlign []bool) {
	dimColCount := len(columns)
	headers = append(groupHeaders(columns), "CALLS", "TOKENS (IN/OUT)", "CACHED", "EST. COST", "SHARE")
	rightAlign = append(make([]bool, dimColCount), true, true, true, true, true)

	for _, r := range report.Rows {
		row := groupCells(columns, r)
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

func widenColumns(widths []int, cells []string) {
	for i, cell := range cells {
		widths[i] = max(widths[i], utf8.RuneCountInString(cell))
	}
}

func formatTableRow(cells []string, widths []int, rightAlign []bool) string {
	return formatStyledTableRow(cells, nil, widths, rightAlign)
}

// Styled cells use the visible text for width calculations.
func formatStyledTableRow(cells, styled []string, widths []int, rightAlign []bool) string {
	var b strings.Builder
	for i, c := range cells {
		if i > 0 {
			b.WriteString("   ")
		}
		pad := widths[i] - utf8.RuneCountInString(c)
		if styled != nil {
			c = styled[i]
		}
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
