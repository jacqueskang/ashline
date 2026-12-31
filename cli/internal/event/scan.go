package event

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// MaxLineBytes bounds memory usage for a single exported OTLP batch.
const MaxLineBytes = 4 << 20 // 4 MiB

// ScanStats summarizes span and input classification.
type ScanStats struct {
	ValidEvents          int
	SkippedLines         int // malformed batches or invalid inference spans
	IgnoredLines         int // unsupported records or non-inference spans
	MissingUsageSpans    int // inference spans missing input or output token counts
	MissingModelSpans    int
	MissingProviderSpans int
}

// ScanEvents scans a single newline-delimited OTLP trace archive.
func ScanEvents(r io.Reader, emit func(Event)) (ScanStats, error) {
	scanner := NewScanner("", emit)
	err := scanner.Scan(r)
	return scanner.Finish(), err
}

// Scanner reads OTLP batches across one or more files. It keeps span IDs
// and attribution metadata until Finish so parent and child spans can arrive
// in either order.
type Scanner struct {
	stats          ScanStats
	emit           func(Event)
	inherit        spanInheritance
	receivedSpans  int
	inferenceSpans int
	usageSpans     int
}

func NewScanner(providerFallback string, emit func(Event)) *Scanner {
	return &Scanner{
		emit: emit,
		inherit: spanInheritance{
			providerFallback: normalizeGenAIProvider(providerFallback),
			spans:            make(map[traceSpanKey]spanAttribution),
		},
	}
}

func (s *Scanner) SpanCounts() (received, inference int) {
	return s.receivedSpans, s.inferenceSpans
}

// UsageSpanCount counts spans with valid usage metadata before attribution and deduplication.
func (s *Scanner) UsageSpanCount() int {
	return s.usageSpans
}

func (s *Scanner) Finish() ScanStats {
	s.inherit.finish(s)
	return s.stats
}

func (s *Scanner) emitEvent(ev Event) {
	s.stats.ValidEvents++
	if s.emit != nil {
		s.emit(ev)
	}
}

func (s *Scanner) Scan(r io.Reader) error {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, oversized, err := readBoundedLine(br, MaxLineBytes)
		switch {
		case oversized:
			s.stats.SkippedLines++
		default:
			if line := bytes.TrimSpace(line); len(line) > 0 {
				s.scanLine(line)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *Scanner) scanLine(line []byte) {
	// Valid single-line OTLP batches avoid the envelope decoder. The JSON
	// validity check lets concatenated export batches reach the envelope parser.
	if line[0] == '{' && hasResourceSpans(line) && json.Valid(line) &&
		s.parseOTLPLine(line) {
		return
	}
	batches := extractOTLPBatches(line, 0)
	if len(batches) == 0 {
		if line[0] == '{' && hasResourceSpans(line) && !json.Valid(line) {
			s.stats.SkippedLines++
		} else {
			s.stats.IgnoredLines++
		}
		return
	}
	for _, batch := range batches {
		if !s.parseOTLPLine(batch) {
			s.stats.IgnoredLines++
		}
	}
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
