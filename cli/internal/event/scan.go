package event

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// MaxLineBytes bounds memory usage per line when scanning mixed production logs
// (valid Ashline events are < 2 KiB; OTel Collector NDJSON batches can reach a few MiB).
const MaxLineBytes = 4 << 20 // 4 MiB

// ScanOptions configures optional parsing behaviors while streaming log input.
type ScanOptions struct {
	OTLP OTLPParseOptions
}

// ScanStats summarizes line classification while streaming log input.
type ScanStats struct {
	ValidEvents        int
	SkippedLines       int // Looked like an Ashline event (or failed validation)
	IgnoredLines       int // Non-Ashline business log noise or oversized line
	AshlineOTLPEvents  int
	GenericGenAIEvents int
}

// ScanEvents streams lines from r with a bounded per-line buffer, unwraps
// supported container/cloud log envelopes, validates every candidate strictly
// against schema/event.v1.json via ParseLine, and invokes fn for each valid event.
func ScanEvents(r io.Reader, fn func(Event)) (ScanStats, error) {
	return ScanEventsWithOptions(r, ScanOptions{}, fn)
}

// ScanEventsWithOptions streams lines from r using opts.
func ScanEventsWithOptions(r io.Reader, opts ScanOptions, fn func(Event)) (ScanStats, error) {
	var stats ScanStats
	br := bufio.NewReaderSize(r, 64*1024)

	for {
		line, oversized, err := readBoundedLine(br, MaxLineBytes)
		if oversized {
			stats.IgnoredLines++
		} else if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				if isOTLPLine(trimmed) {
					events, skipped, ignored, ashlineCount, genericCount := parseOTLPLineDetailed(trimmed, opts.OTLP)
					stats.SkippedLines += skipped
					stats.IgnoredLines += ignored
					stats.AshlineOTLPEvents += ashlineCount
					stats.GenericGenAIEvents += genericCount
					for _, ev := range events {
						stats.ValidEvents++
						if fn != nil {
							fn(ev)
						}
					}
				} else {
					cands, looksLike := ExtractCandidates(trimmed)
					if len(cands) == 0 {
						if looksLike {
							stats.SkippedLines++
						} else {
							stats.IgnoredLines++
						}
					} else {
						for _, cand := range cands {
							ev, parseErr := ParseLine(cand)
							if parseErr != nil {
								if LooksLikeAshline(cand) {
									stats.SkippedLines++
								} else {
									stats.IgnoredLines++
								}
								continue
							}
							stats.ValidEvents++
							if fn != nil {
								fn(ev)
							}
						}
					}
				}
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return stats, err
		}
	}

	return stats, nil
}

// readBoundedLine reads up to maxBytes until '\n' or EOF. If a line exceeds
// maxBytes, it discards the remainder of the line up to '\n' and reports
// oversized=true without allocating unbounded memory.
func readBoundedLine(br *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var buf []byte
	oversized := false

	for {
		frag, err := br.ReadSlice('\n')
		if !oversized {
			if len(buf)+len(frag) > maxBytes {
				oversized = true
				buf = nil
			} else if len(buf) == 0 && err != bufio.ErrBufferFull {
				return frag, false, err
			} else {
				buf = append(buf, frag...)
			}
		}

		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, oversized, err
	}
}
