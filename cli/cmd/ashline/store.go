package main

import (
	"bufio"
	"compress/gzip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
)

const (
	defaultDir        = ".ashline"
	defaultLegacyFile = ".ashline/events.jsonl"
)

var (
	dailyFilePattern  = regexp.MustCompile(`^events-(\d{4}-\d{2}-\d{2})\.jsonl$`)
	slashDatePattern  = regexp.MustCompile(`(?:^|/)(\d{4})/(\d{2})/(\d{2})(?:/|$)`)
	hyphenDatePattern = regexp.MustCompile(`(?:^|[^0-9])(\d{4}-\d{2}-\d{2})(?:[^0-9]|$)`)
)

type streamOptions struct {
	since       *time.Time
	until       *time.Time
	noDedupe    bool
	otelGenAI   bool
	featureAttr string
}

type streamSummary struct {
	Source             string
	SkippedLines       int
	IgnoredLines       int
	DuplicatesSkipped  int
	AshlineOTLPEvents  int
	GenericGenAIEvents int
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

func parseKeepDays(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimSuffix(s, "d")
	if s == "" {
		return 0, &argError{msg: "invalid --keep value " + strconv.Quote(raw) + " (expected positive integer or Nd)"}
	}
	days, err := strconv.Atoi(s)
	if err != nil || days < 1 {
		return 0, &argError{msg: "invalid --keep value " + strconv.Quote(raw) + " (expected positive integer or Nd)"}
	}
	return days, nil
}

func parseBeforeDate(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	day, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, &argError{msg: "invalid --before value " + strconv.Quote(raw) + " (expected YYYY-MM-DD)"}
	}
	return day.UTC(), nil
}

// resolveTargets validates and expands input paths (defaulting to .ashline
// when empty, falling back to .ashline/events.jsonl so missing-default errors
// stay informative).
func resolveTargets(paths []string) (targets []string, source string, err error) {
	if len(paths) == 0 {
		if info, statErr := os.Stat(defaultDir); statErr == nil && info.IsDir() {
			return []string{defaultDir}, defaultDir, nil
		}
		if _, statErr := os.Stat(defaultLegacyFile); statErr != nil {
			return nil, defaultLegacyFile, statErr
		}
		return []string{defaultLegacyFile}, defaultLegacyFile, nil
	}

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
	var deduper *idDeduper
	if !opts.noDedupe {
		deduper = newIDDeduper()
	}

	handleEvent := func(ev event.Event) {
		if !inWindow(ev.TS, opts.since, opts.until) {
			return
		}
		if deduper != nil && deduper.Seen(ev.EventID) {
			summary.DuplicatesSkipped++
			return
		}
		if emit != nil {
			emit(ev)
		}
	}

	for _, target := range targets {
		if target == "-" {
			if err := streamFromReader(stdin, opts, &summary, handleEvent); err != nil {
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
			if err := streamFromFile(target, opts, &summary, handleEvent); err != nil {
				summary.Source = target
				return summary, err
			}
			continue
		}

		files, err := collectArchiveFiles(target, opts.since, opts.until)
		if err != nil {
			summary.Source = target
			return summary, err
		}
		for _, fp := range files {
			if err := streamFromFile(fp, opts, &summary, handleEvent); err != nil {
				summary.Source = fp
				return summary, err
			}
		}
	}

	return summary, nil
}

func collectArchiveFiles(root string, since, until *time.Time) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		name := d.Name()
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)

		if d.IsDir() {
			if strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			if shouldPruneDatePath(relSlash, since, until) {
				return filepath.SkipDir
			}
			return nil
		}

		if !isCandidateArchiveFile(name) {
			return nil
		}
		if shouldPruneDatePath(relSlash, since, until) {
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

// shouldPruneDatePath conservatively skips clearly dated directories/files
// outside [since, until), keeping a full +1 day buffer past until so
// cross-midnight buffered log shards are never dropped.
func shouldPruneDatePath(relSlash string, since, until *time.Time) bool {
	if since == nil && until == nil {
		return false
	}
	day, ok := extractDateFromPath(relSlash)
	if !ok {
		return false
	}
	if since != nil {
		nextDay := day.AddDate(0, 0, 1)
		if !nextDay.After(*since) {
			return true
		}
	}
	if until != nil {
		untilDay := until.UTC().Truncate(24 * time.Hour)
		// Keep day <= untilDay + 1 day as a cross-midnight buffer.
		if day.After(untilDay.AddDate(0, 0, 1)) {
			return true
		}
	}
	return false
}

func extractDateFromPath(relSlash string) (time.Time, bool) {
	if m := slashDatePattern.FindStringSubmatch(relSlash); m != nil {
		if d, err := time.Parse("2006-01-02", m[1]+"-"+m[2]+"-"+m[3]); err == nil {
			return d.UTC(), true
		}
	}
	if m := hyphenDatePattern.FindStringSubmatch(relSlash); m != nil {
		if d, err := time.Parse("2006-01-02", m[1]); err == nil {
			return d.UTC(), true
		}
	}
	return time.Time{}, false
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

func streamFromFile(path string, opts streamOptions, summary *streamSummary, handle func(event.Event)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return streamFromReader(f, opts, summary, handle)
}

func streamFromReader(r io.Reader, opts streamOptions, summary *streamSummary, handle func(event.Event)) error {
	reader, closeFn, err := openMaybeGzip(r)
	if err != nil {
		return err
	}
	defer closeFn()

	stats, err := event.ScanEventsWithOptions(reader, event.ScanOptions{
		OTLP: event.OTLPParseOptions{
			AllowGenericGenAI: opts.otelGenAI,
			FeatureAttr:       opts.featureAttr,
		},
	}, handle)
	summary.SkippedLines += stats.SkippedLines
	summary.IgnoredLines += stats.IgnoredLines
	summary.AshlineOTLPEvents += stats.AshlineOTLPEvents
	summary.GenericGenAIEvents += stats.GenericGenAIEvents
	return err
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
