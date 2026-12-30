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
	ValidEvents       int
	SkippedLines      int // malformed batches or invalid inference spans
	IgnoredLines      int // unsupported records or non-inference spans
	MissingUsageSpans int // inference spans missing input or output token counts
}

// ScanEvents streams newline-delimited OTLP trace batches with bounded memory.
func ScanEvents(r io.Reader, featureAttr string, emit func(Event)) (ScanStats, error) {
	var stats ScanStats
	if err := ValidateFeatureAttr(featureAttr); err != nil {
		return stats, err
	}
	if featureAttr == "" {
		featureAttr = DefaultFeatureAttr
	}
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, oversized, err := readBoundedLine(br, MaxLineBytes)
		switch {
		case oversized:
			stats.SkippedLines++
		default:
			if line := bytes.TrimSpace(line); len(line) > 0 {
				scanLine(line, featureAttr, &stats, emit)
			}
		}
		if errors.Is(err, io.EOF) {
			return stats, nil
		}
		if err != nil {
			return stats, err
		}
	}
}

func scanLine(line []byte, featureAttr string, stats *ScanStats, emit func(Event)) {
	// Valid single-line OTLP batches avoid the envelope decoder. The JSON
	// validity check lets concatenated export batches reach the envelope parser.
	if line[0] == '{' && hasResourceSpans(line) && json.Valid(line) &&
		parseOTLPLine(line, featureAttr, stats, emit) {
		return
	}
	batches := extractOTLPBatches(line, 0)
	if len(batches) == 0 {
		if line[0] == '{' && hasResourceSpans(line) && !json.Valid(line) {
			stats.SkippedLines++
		} else {
			stats.IgnoredLines++
		}
		return
	}
	for _, batch := range batches {
		if !parseOTLPLine(batch, featureAttr, stats, emit) {
			stats.IgnoredLines++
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
