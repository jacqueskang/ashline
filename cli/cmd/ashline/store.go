package main

import (
	"fmt"
	"io"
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

var dailyFilePattern = regexp.MustCompile(`^events-(\d{4}-\d{2}-\d{2})\.jsonl$`)

func parseSince(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("invalid --since value %q", raw)
	}
	lower := strings.ToLower(s)
	if strings.HasSuffix(lower, "d") && len(lower) > 1 {
		days, err := strconv.Atoi(lower[:len(lower)-1])
		if err != nil || days < 1 {
			return time.Time{}, fmt.Errorf("invalid --since value %q (expected positive Nd, Nh, YYYY-MM-DD, or RFC3339)", raw)
		}
		return now.UTC().Add(-time.Duration(days) * 24 * time.Hour), nil
	}
	if strings.HasSuffix(lower, "h") && len(lower) > 1 {
		hours, err := strconv.Atoi(lower[:len(lower)-1])
		if err != nil || hours < 1 {
			return time.Time{}, fmt.Errorf("invalid --since value %q (expected positive Nd, Nh, YYYY-MM-DD, or RFC3339)", raw)
		}
		return now.UTC().Add(-time.Duration(hours) * time.Hour), nil
	}
	if day, err := time.Parse("2006-01-02", s); err == nil {
		return day.UTC(), nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid --since value %q (expected Nd, Nh, YYYY-MM-DD, or RFC3339)", raw)
}

func parseKeepDays(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimSuffix(s, "d")
	if s == "" {
		return 0, fmt.Errorf("invalid --keep value %q (expected positive integer or Nd)", raw)
	}
	days, err := strconv.Atoi(s)
	if err != nil || days < 1 {
		return 0, fmt.Errorf("invalid --keep value %q (expected positive integer or Nd)", raw)
	}
	return days, nil
}

func parseBeforeDate(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	day, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --before value %q (expected YYYY-MM-DD)", raw)
	}
	return day.UTC(), nil
}

func loadEvents(path string, stdin io.Reader, since *time.Time) (event.ParseResult, string, error) {
	if path == "-" {
		parsed, err := event.ParseJSONL(stdin)
		if err != nil {
			return event.ParseResult{}, "stdin", err
		}
		return filterBySince(parsed, since), "stdin", nil
	}

	target := path
	if target == "" {
		if info, err := os.Stat(defaultDir); err == nil && info.IsDir() {
			target = defaultDir
		} else {
			target = defaultLegacyFile
		}
	}

	info, err := os.Stat(target)
	if err != nil {
		return event.ParseResult{}, target, err
	}
	if info.IsDir() {
		parsed, err := loadDirEvents(target, since)
		if err != nil {
			return event.ParseResult{}, target, err
		}
		return parsed, target, nil
	}

	parsed, err := loadFileEvents(target)
	if err != nil {
		return event.ParseResult{}, target, err
	}
	return filterBySince(parsed, since), target, nil
}

func loadFileEvents(filePath string) (event.ParseResult, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return event.ParseResult{}, err
	}
	defer f.Close()
	return event.ParseJSONL(f)
}

func loadDirEvents(dir string, since *time.Time) (event.ParseResult, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return event.ParseResult{}, err
	}

	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "events.jsonl" {
			files = append(files, name)
			continue
		}
		if m := dailyFilePattern.FindStringSubmatch(name); m != nil {
			if since != nil {
				if fileDay, parseErr := time.Parse("2006-01-02", m[1]); parseErr == nil {
					nextDay := fileDay.UTC().AddDate(0, 0, 1)
					if !nextDay.After(*since) {
						continue
					}
				}
			}
			files = append(files, name)
		}
	}
	sort.Strings(files)

	var combined event.ParseResult
	for _, name := range files {
		parsed, err := loadFileEvents(filepath.Join(dir, name))
		if err != nil {
			return event.ParseResult{}, err
		}
		combined.SkippedLines += parsed.SkippedLines
		combined.Events = append(combined.Events, parsed.Events...)
	}
	return filterBySince(combined, since), nil
}

func filterBySince(res event.ParseResult, since *time.Time) event.ParseResult {
	if since == nil {
		return res
	}
	filtered := make([]event.Event, 0, len(res.Events))
	for _, ev := range res.Events {
		if !ev.TS.Before(*since) {
			filtered = append(filtered, ev)
		}
	}
	res.Events = filtered
	return res
}
