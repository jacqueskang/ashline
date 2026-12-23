package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func marshalPack(p outputPack) ([]byte, error) {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal intel pack: %w", err)
	}
	return append(b, '\n'), nil
}

func writeFileAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ashline-intelgen-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

func writeReportIfRequested(path, content string) error {
	if path == "" {
		return nil
	}
	return writeFileAtomic(path, []byte(content))
}

func writeStatsSection(b *strings.Builder, stats runStats) {
	fmt.Fprintf(b, "- **Models:** %d total (%d curated [%d dual-source, %d single-source, %d static, %d override], %d auto-ingested)\n",
		stats.total, stats.curated, stats.dual, stats.single, stats.static, stats.overrides, stats.auto)
	fmt.Fprintf(b, "- **Providers:** %s\n", formatProviderCounts(stats.providerCounts))
	if len(stats.skippedAuto) > 0 {
		fmt.Fprintf(b, "- **Skipped malformed auto-ingested entries (%d):**\n", len(stats.skippedAuto))
		for _, s := range stats.skippedAuto {
			fmt.Fprintf(b, "  - %s\n", s)
		}
	}
}

func buildUnchangedReport(now time.Time, baselineLabel, packVersion string, stats runStats) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Model Intelligence Update — Unchanged\n\n")
	fmt.Fprintf(&b, "- **Checked at (UTC):** `%s`\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Baseline:** %s\n", baselineLabel)
	fmt.Fprintf(&b, "- **Pack version (preserved):** `%s`\n", packVersion)
	writeStatsSection(&b, stats)
	fmt.Fprintf(&b, "- **Result:** Semantic model data matches live pack; original bytes preserved for stable ETag.\n")
	return b.String()
}

func buildChangedReport(now time.Time, baselineLabel, packVersion string, stats runStats, diffs []modelDiff) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Model Intelligence Update — Changed\n\n")
	fmt.Fprintf(&b, "- **Generated at (UTC):** `%s`\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Baseline:** %s\n", baselineLabel)
	fmt.Fprintf(&b, "- **New pack version:** `%s`\n", packVersion)
	writeStatsSection(&b, stats)
	b.WriteByte('\n')

	if len(diffs) == 0 {
		fmt.Fprintf(&b, "No semantic model changes relative to baseline (initial live pack bootstrap).\n")
		return b.String()
	}

	fmt.Fprintf(&b, "| Model | Change | Details |\n")
	fmt.Fprintf(&b, "| --- | --- | --- |\n")
	for _, d := range diffs {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", d.ModelID, d.Kind, strings.Join(d.Details, "; "))
	}
	return b.String()
}

func buildBlockedReport(now time.Time, baselineLabel string, cfg config, stats runStats, anomalies []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Model Intelligence Update — BLOCKED\n\n")
	fmt.Fprintf(&b, "- **Checked at (UTC):** `%s`\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Baseline:** %s\n", baselineLabel)
	fmt.Fprintf(&b, "- **Thresholds:** cross-source diff `<= %.2f%%`, price jump `<= %.2f%%`, max model drop `<= %.2f%%`\n",
		cfg.maxSourceDiff, cfg.maxJumpPct, cfg.maxDropPct)
	writeStatsSection(&b, stats)
	fmt.Fprintf(&b, "- **Anomalies (%d):**\n\n", len(anomalies))
	for _, a := range anomalies {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	fmt.Fprintf(&b, "\nNo publishable JSON artifact was written. Review the anomalies above or apply an explicit override in `intel/curated.v1.json` if a price change is legitimate.\n")
	return b.String()
}
