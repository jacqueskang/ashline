package event

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"time"
)

const maxEnvelopeDepth = 3

var (
	// K8s CRI prefix and timestamp-only cloud-log prefix.
	criPrefixPattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))\s+(stdout|stderr)\s+([FP])\s+(.*)$`)
	tsPrefixPattern  = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))\s+(\{.*)$`)
)

// extractOTLPBatches unwraps OTLP trace batches from supported log envelopes.
func extractOTLPBatches(line []byte, depth int) [][]byte {
	line = bytes.TrimSpace(line)
	if depth > maxEnvelopeDepth || len(line) == 0 {
		return nil
	}

	if match := criPrefixPattern.FindSubmatch(line); match != nil {
		// Partial CRI chunks are not standalone batches.
		if _, err := time.Parse(time.RFC3339Nano, string(match[1])); err == nil && bytes.Equal(match[3], []byte("F")) {
			return extractOTLPBatches(match[4], depth+1)
		}
		return nil
	}
	if line[0] != '{' {
		if match := tsPrefixPattern.FindSubmatch(line); match != nil {
			if _, err := time.Parse(time.RFC3339Nano, string(match[1])); err == nil {
				return extractOTLPBatches(match[2], depth+1)
			}
		}
		return nil
	}

	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(line, &envelope); err != nil {
		var batches [][]byte
		if objects, multi := splitConcatenatedJSON(line); multi {
			for _, object := range objects {
				batches = append(batches, extractOTLPBatches(object, depth+1)...)
			}
		}
		return batches
	}

	if _, exists := envelope["resourceSpans"]; exists {
		return [][]byte{line}
	}
	if raw := envelope["logEvents"]; raw != nil {
		var messageType string
		var events []struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(envelope["messageType"], &messageType) == nil && messageType == "DATA_MESSAGE" &&
			json.Unmarshal(raw, &events) == nil {
			var batches [][]byte
			for _, event := range events {
				batches = append(batches, extractOTLPBatches([]byte(event.Message), depth+1)...)
			}
			return batches
		}
	}

	for _, key := range []string{"jsonPayload", "properties"} {
		if raw := envelope[key]; raw != nil {
			if batches := extractOTLPBatches(raw, depth+1); len(batches) > 0 {
				return batches
			}
		}
	}
	for _, key := range []string{"log", "Log", "message", "Message", "msg", "textPayload", "resultDescription", "ResultDescription"} {
		var inner string
		if raw := envelope[key]; raw != nil && json.Unmarshal(raw, &inner) == nil {
			if batches := extractOTLPBatches([]byte(inner), depth+1); len(batches) > 0 {
				return batches
			}
		}
	}
	return nil
}

// splitConcatenatedJSON splits lines containing multiple back-to-back JSON
// objects (e.g. AWS Kinesis Firehose output: {...}{...}) without newlines.
// Returns (objects, true) only when 2+ valid JSON objects are present.
func splitConcatenatedJSON(data []byte) ([][]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var objs [][]byte
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if err == io.EOF {
				break
			}
			return nil, false
		}
		t := bytes.TrimSpace(raw)
		if len(t) == 0 || t[0] != '{' {
			return nil, false
		}
		objs = append(objs, t)
	}
	if len(objs) < 2 {
		return nil, false
	}
	return objs, true
}
