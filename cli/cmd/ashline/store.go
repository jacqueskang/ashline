package main

import (
	"bufio"
	"compress/gzip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
)

type streamOptions struct {
	since            *time.Time
	until            *time.Time
	providerFallback string
}

type streamSummary struct {
	Source               string
	SkippedLines         int
	IgnoredLines         int
	DuplicatesSkipped    int
	MissingUsageSpans    int
	MissingModelSpans    int
	MissingProviderSpans int
	MatchedSpans         int
}

func (s *streamSummary) setScanStats(stats event.ScanStats) {
	s.SkippedLines = stats.SkippedLines
	s.IgnoredLines = stats.IgnoredLines
	s.MissingUsageSpans = stats.MissingUsageSpans
	s.MissingModelSpans = stats.MissingModelSpans
	s.MissingProviderSpans = stats.MissingProviderSpans
}

func parseSince(raw string, now time.Time) (time.Time, error) {
	return parseTimeBound("--since", raw, now)
}

func parseUntil(raw string, now time.Time) (time.Time, error) {
	return parseTimeBound("--until", raw, now)
}

func parseTimeBound(flagName, raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errInvalidBound(flagName, raw)
	}
	lower := strings.ToLower(s)
	if strings.HasSuffix(lower, "d") && len(lower) > 1 {
		days, err := strconv.Atoi(lower[:len(lower)-1])
		if err != nil || days < 1 {
			return time.Time{}, errInvalidBound(flagName, raw)
		}
		return now.UTC().Add(-time.Duration(days) * 24 * time.Hour), nil
	}
	if strings.HasSuffix(lower, "h") && len(lower) > 1 {
		hours, err := strconv.Atoi(lower[:len(lower)-1])
		if err != nil || hours < 1 {
			return time.Time{}, errInvalidBound(flagName, raw)
		}
		return now.UTC().Add(-time.Duration(hours) * time.Hour), nil
	}
	if day, err := time.Parse("2006-01-02", s); err == nil {
		return day.UTC(), nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC(), nil
	}
	return time.Time{}, errInvalidBound(flagName, raw)
}

func errInvalidBound(flagName, raw string) error {
	return &argError{msg: "invalid " + flagName + " value " + strconv.Quote(raw) + " (expected positive Nd, Nh, YYYY-MM-DD, or RFC3339)"}
}

type argError struct{ msg string }

func (e *argError) Error() string { return e.msg }

// resolveTargets validates the explicit files, directories, and stdin targets.
func resolveTargets(paths []string) (targets []string, source string, err error) {
	labels := make([]string, 0, len(paths))
	targets = make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "-" {
			targets = append(targets, "-")
			labels = append(labels, "stdin")
			continue
		}
		if _, statErr := os.Stat(p); statErr != nil {
			return nil, p, statErr
		}
		targets = append(targets, p)
		labels = append(labels, p)
	}
	return targets, strings.Join(labels, ", "), nil
}

func streamEvents(targets []string, source string, stdin io.Reader, opts streamOptions, emit func(event.Event)) (streamSummary, error) {
	summary := streamSummary{Source: source}
	deduper := newIDDeduper()

	handleEvent := func(ev event.Event) {
		if !inWindow(ev.TS, opts.since, opts.until) {
			return
		}
		if deduper.Seen(ev.EventID) {
			summary.DuplicatesSkipped++
			return
		}
		summary.MatchedSpans++
		if emit != nil {
			emit(ev)
		}
	}

	scanner := event.NewScanner(opts.providerFallback, handleEvent)
	for _, target := range targets {
		if target == "-" {
			if err := streamFromReader(stdin, scanner); err != nil {
				summary.Source = "stdin"
				return summary, err
			}
			continue
		}

		info, err := os.Stat(target)
		if err != nil {
			summary.Source = target
			return summary, err
		}
		if !info.IsDir() {
			if err := streamFromFile(target, scanner); err != nil {
				summary.Source = target
				return summary, err
			}
			continue
		}

		files, err := collectArchiveFiles(target)
		if err != nil {
			summary.Source = target
			return summary, err
		}
		for _, fp := range files {
			if err := streamFromFile(fp, scanner); err != nil {
				summary.Source = fp
				return summary, err
			}
		}
	}

	summary.setScanStats(scanner.Finish())
	return summary, nil
}

// Collect all files in the selected archive. A usage span within the time
// window can have parents written to files dated outside the window.
func collectArchiveFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		name := d.Name()

		if d.IsDir() {
			if strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}

		if !isCandidateArchiveFile(name) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// isCandidateArchiveFile accepts extensionless files (e.g. AWS Firehose output)
// and common log/archive extensions while ignoring unrelated dotfiles/docs.
func isCandidateArchiveFile(name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case "", ".jsonl", ".ndjson", ".log", ".json", ".gz":
		return true
	default:
		return false
	}
}

func inWindow(ts time.Time, since, until *time.Time) bool {
	if since != nil && ts.Before(*since) {
		return false
	}
	if until != nil && !ts.Before(*until) {
		return false
	}
	return true
}

func streamFromFile(path string, scanner *event.Scanner) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return streamFromReader(f, scanner)
}

func streamFromReader(r io.Reader, scanner *event.Scanner) error {
	reader, closeFn, err := openMaybeGzip(r)
	if err != nil {
		return err
	}
	defer closeFn()

	return scanner.Scan(reader)
}

// openMaybeGzip peeks the first 2 bytes for gzip magic bytes (0x1f 0x8b) and
// wraps r transparently, handling extensionless Firehose files and gzipped stdin.
func openMaybeGzip(r io.Reader) (io.Reader, func() error, error) {
	br := bufio.NewReader(r)
	magic, err := br.Peek(2)
	if err == nil && len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, gzErr := gzip.NewReader(br)
		if gzErr != nil {
			return nil, nil, gzErr
		}
		return gz, gz.Close, nil
	}
	return br, func() error { return nil }, nil
}
