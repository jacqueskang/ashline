package render

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
)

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
		return "1 invalid record"
	}
	return fmt.Sprintf("%s invalid records", formatInt(int64(n)))
}
