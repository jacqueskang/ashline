package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type pruneCandidate struct {
	name string
	path string
	size int64
}

func runPrune(args []string, stdout, stderr io.Writer, nowFn func() time.Time) int {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(stderr)

	keepStr := fs.String("keep", "", "keep the most recent N UTC days (e.g. 30d or 7)")
	beforeStr := fs.String("before", "", "remove daily files dated strictly before YYYY-MM-DD (UTC)")
	dryRun := fs.Bool("dry-run", false, "list files that would be removed without deleting them")

	flagArgs, posArgs, err := splitFlagsAndPositionals(args)
	if err != nil {
		fmt.Fprintf(stderr, "ashline prune: %v\n", err)
		return 2
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	posArgs = append(posArgs, fs.Args()...)
	if len(posArgs) > 1 {
		fmt.Fprintf(stderr, "ashline prune: expected at most 1 directory argument, got %d\n", len(posArgs))
		return 2
	}

	hasKeep := *keepStr != ""
	hasBefore := *beforeStr != ""
	if hasKeep == hasBefore {
		fmt.Fprintln(stderr, "ashline prune: specify exactly one of --keep <Nd> or --before <YYYY-MM-DD>")
		return 2
	}

	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	var cutoffDay time.Time
	if hasKeep {
		days, err := parseKeepDays(*keepStr)
		if err != nil {
			fmt.Fprintf(stderr, "ashline prune: %v\n", err)
			return 2
		}
		todayUTC := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		cutoffDay = todayUTC.AddDate(0, 0, -(days - 1))
	} else {
		beforeDay, err := parseBeforeDate(*beforeStr)
		if err != nil {
			fmt.Fprintf(stderr, "ashline prune: %v\n", err)
			return 2
		}
		cutoffDay = beforeDay
	}

	dir := defaultDir
	if len(posArgs) == 1 {
		dir = posArgs[0]
	}

	candidates, hasLegacy, err := findPruneCandidates(dir, cutoffDay)
	if err != nil {
		fmt.Fprintf(stderr, "ashline prune: %v\n", err)
		return 1
	}

	cutoffLabel := cutoffDay.Format("2006-01-02")
	if len(candidates) == 0 {
		fmt.Fprintf(stdout, "Nothing to prune in %s (cutoff: %s).\n", dir, cutoffLabel)
		if hasLegacy {
			fmt.Fprintln(stdout, "Note: legacy undated events.jsonl is preserved and never auto-pruned.")
		}
		return 0
	}

	var totalBytes int64
	for _, c := range candidates {
		totalBytes += c.size
	}
	sizeKB := float64(totalBytes) / 1024.0

	if *dryRun {
		fmt.Fprintf(stdout, "Dry run: would remove %d file(s) (%.2f KB) before %s:\n", len(candidates), sizeKB, cutoffLabel)
		for _, c := range candidates {
			fmt.Fprintf(stdout, "  %s\n", c.name)
		}
		if hasLegacy {
			fmt.Fprintln(stdout, "Note: legacy undated events.jsonl is preserved and never auto-pruned.")
		}
		return 0
	}

	for _, c := range candidates {
		if err := os.Remove(c.path); err != nil {
			fmt.Fprintf(stderr, "ashline prune: failed to remove %q: %v\n", c.path, err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "Pruned %d file(s) (%.2f KB) before %s.\n", len(candidates), sizeKB, cutoffLabel)
	if hasLegacy {
		fmt.Fprintln(stdout, "Note: legacy undated events.jsonl is preserved and never auto-pruned.")
	}
	return 0
}

func findPruneCandidates(dir string, cutoffDay time.Time) ([]pruneCandidate, bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false, fmt.Errorf("failed to read directory %q: %w", dir, err)
	}

	var candidates []pruneCandidate
	hasLegacy := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "events.jsonl" {
			hasLegacy = true
			continue
		}
		m := dailyFilePattern.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		fileDay, err := time.Parse("2006-01-02", m[1])
		if err != nil || !fileDay.UTC().Before(cutoffDay) {
			continue
		}
		var size int64
		if info, statErr := entry.Info(); statErr == nil {
			size = info.Size()
		}
		candidates = append(candidates, pruneCandidate{
			name: name,
			path: filepath.Join(dir, name),
			size: size,
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].name < candidates[j].name
	})
	return candidates, hasLegacy, nil
}
