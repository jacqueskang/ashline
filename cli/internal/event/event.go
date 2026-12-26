// Package event parses and validates Ashline usage event JSONL records
// strictly conforming to schema/event.v1.json.
package event

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// SchemaVersionV1 is the only supported event schema version.
	SchemaVersionV1 = "1"
	// EventMarkerV1 is the optional Ashline-exclusive marker for unambiguous
	// detection and log routing in mixed stdout streams.
	EventMarkerV1 = "event.v1"
)

var (
	tsPattern       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)
	providerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

	validOutcomes = map[string]struct{}{
		"success":   {},
		"error":     {},
		"timeout":   {},
		"cancelled": {},
	}
)

// Event represents a validated metadata-only Ashline usage event (v1).
type Event struct {
	SchemaVersion        string
	EventID              string
	TS                   time.Time
	AppID                string
	Provider             string
	Model                string
	TokensIn             int64
	TokensOut            int64
	TokensCached         *int64
	TokensCacheWrite     *int64
	TokensReasoning      *int64
	ReasoningEffort      *string
	UsesTools            *bool
	UsesStructuredOutput *bool
	Feature              *string
	Team                 *string
	Env                  *string
	SessionID            *string
	LatencyMS            *int64
	StatusCode           *int
	RetryCount           *int64
	IsStream             *bool
	OutcomeStatus        *string
	SDK                  *string
}

// rawEvent mirrors schema/event.v1.json properties exactly so
// json.Decoder.DisallowUnknownFields rejects any unexpected keys
// (such as prompt, response, messages, or api_key).
type rawEvent struct {
	Ashline              json.RawMessage `json:"ashline"`
	SchemaVersion        json.RawMessage `json:"schema_version"`
	EventID              json.RawMessage `json:"event_id"`
	TS                   json.RawMessage `json:"ts"`
	AppID                json.RawMessage `json:"app_id"`
	Provider             json.RawMessage `json:"provider"`
	Model                json.RawMessage `json:"model"`
	TokensIn             json.RawMessage `json:"tokens_in"`
	TokensOut            json.RawMessage `json:"tokens_out"`
	TokensCached         json.RawMessage `json:"tokens_cached"`
	TokensCacheWrite     json.RawMessage `json:"tokens_cache_write"`
	TokensReasoning      json.RawMessage `json:"tokens_reasoning"`
	ReasoningEffort      json.RawMessage `json:"reasoning_effort"`
	UsesTools            json.RawMessage `json:"uses_tools"`
	UsesStructuredOutput json.RawMessage `json:"uses_structured_output"`
	Feature              json.RawMessage `json:"feature"`
	Team                 json.RawMessage `json:"team"`
	Env                  json.RawMessage `json:"env"`
	SessionID            json.RawMessage `json:"session_id"`
	LatencyMS            json.RawMessage `json:"latency_ms"`
	StatusCode           json.RawMessage `json:"status_code"`
	RetryCount           json.RawMessage `json:"retry_count"`
	IsStream             json.RawMessage `json:"is_stream"`
	OutcomeStatus        json.RawMessage `json:"outcome_status"`
	SDK                  json.RawMessage `json:"sdk"`
}

// ParseResult holds validated events and the count of skipped invalid lines.
type ParseResult struct {
	Events       []Event
	SkippedLines int
}

// ParseJSONL reads newline-delimited JSON events from r, validating each line
// against schema/event.v1.json. Blank lines are ignored; invalid lines are
// skipped and counted in ParseResult.SkippedLines.
func ParseJSONL(r io.Reader) (ParseResult, error) {
	var res ParseResult
	br := bufio.NewReader(r)

	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				ev, parseErr := ParseLine(trimmed)
				if parseErr != nil {
					res.SkippedLines++
				} else {
					res.Events = append(res.Events, ev)
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return res, err
		}
	}

	return res, nil
}

// ParseLine parses and strictly validates a single JSON event line.
func ParseLine(line []byte) (Event, error) {
	var ev Event

	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()

	var raw rawEvent
	if err := dec.Decode(&raw); err != nil {
		return ev, fmt.Errorf("invalid json: %w", err)
	}
	// Reject trailing tokens after the JSON object.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return ev, errors.New("trailing data after json object")
	}

	// Optional Ashline-exclusive marker.
	if len(raw.Ashline) > 0 {
		marker, markerErr := decodeRequiredString("ashline", raw.Ashline, 1, 32)
		if markerErr != nil {
			return ev, markerErr
		}
		if marker != EventMarkerV1 {
			return ev, fmt.Errorf("unsupported ashline marker: %q", marker)
		}
	}

	// Required fields.
	schemaVersion, err := decodeRequiredString("schema_version", raw.SchemaVersion, 1, 16)
	if err != nil {
		return ev, err
	}
	if schemaVersion != SchemaVersionV1 {
		return ev, fmt.Errorf("unsupported schema_version: %q", schemaVersion)
	}
	ev.SchemaVersion = schemaVersion

	ev.EventID, err = decodeRequiredString("event_id", raw.EventID, 1, 128)
	if err != nil {
		return ev, err
	}

	tsStr, err := decodeRequiredString("ts", raw.TS, 1, 64)
	if err != nil {
		return ev, err
	}
	if !tsPattern.MatchString(tsStr) {
		return ev, fmt.Errorf("invalid ts format: %q", tsStr)
	}
	ts, err := time.Parse(time.RFC3339Nano, tsStr)
	if err != nil {
		return ev, fmt.Errorf("invalid ts value: %w", err)
	}
	ev.TS = ts.UTC()

	ev.AppID, err = decodeRequiredString("app_id", raw.AppID, 1, 128)
	if err != nil {
		return ev, err
	}

	ev.Provider, err = decodeRequiredString("provider", raw.Provider, 1, 64)
	if err != nil {
		return ev, err
	}
	if !providerPattern.MatchString(ev.Provider) {
		return ev, fmt.Errorf("invalid provider format: %q", ev.Provider)
	}

	ev.Model, err = decodeRequiredString("model", raw.Model, 1, 128)
	if err != nil {
		return ev, err
	}

	ev.TokensIn, err = decodeRequiredInt("tokens_in", raw.TokensIn, 0)
	if err != nil {
		return ev, err
	}

	ev.TokensOut, err = decodeRequiredInt("tokens_out", raw.TokensOut, 0)
	if err != nil {
		return ev, err
	}

	// Optional fields.
	ev.TokensCached, err = decodeOptionalInt("tokens_cached", raw.TokensCached, 0)
	if err != nil {
		return ev, err
	}
	ev.TokensCacheWrite, err = decodeOptionalInt("tokens_cache_write", raw.TokensCacheWrite, 0)
	if err != nil {
		return ev, err
	}
	ev.TokensReasoning, err = decodeOptionalInt("tokens_reasoning", raw.TokensReasoning, 0)
	if err != nil {
		return ev, err
	}
	ev.ReasoningEffort, err = decodeOptionalString("reasoning_effort", raw.ReasoningEffort, 1, 32)
	if err != nil {
		return ev, err
	}
	ev.UsesTools, err = decodeOptionalBool("uses_tools", raw.UsesTools)
	if err != nil {
		return ev, err
	}
	ev.UsesStructuredOutput, err = decodeOptionalBool("uses_structured_output", raw.UsesStructuredOutput)
	if err != nil {
		return ev, err
	}
	ev.Feature, err = decodeOptionalString("feature", raw.Feature, 1, 128)
	if err != nil {
		return ev, err
	}
	ev.Team, err = decodeOptionalString("team", raw.Team, 1, 128)
	if err != nil {
		return ev, err
	}
	ev.Env, err = decodeOptionalString("env", raw.Env, 1, 64)
	if err != nil {
		return ev, err
	}
	ev.SessionID, err = decodeOptionalString("session_id", raw.SessionID, 1, 128)
	if err != nil {
		return ev, err
	}
	ev.LatencyMS, err = decodeOptionalInt("latency_ms", raw.LatencyMS, 0)
	if err != nil {
		return ev, err
	}
	statusCode64, err := decodeOptionalInt("status_code", raw.StatusCode, 0)
	if err != nil {
		return ev, err
	}
	if statusCode64 != nil {
		if *statusCode64 > 599 {
			return ev, fmt.Errorf("status_code out of range: %d", *statusCode64)
		}
		sc := int(*statusCode64)
		ev.StatusCode = &sc
	}
	ev.RetryCount, err = decodeOptionalInt("retry_count", raw.RetryCount, 0)
	if err != nil {
		return ev, err
	}
	ev.IsStream, err = decodeOptionalBool("is_stream", raw.IsStream)
	if err != nil {
		return ev, err
	}
	ev.OutcomeStatus, err = decodeOptionalString("outcome_status", raw.OutcomeStatus, 1, 32)
	if err != nil {
		return ev, err
	}
	if ev.OutcomeStatus != nil {
		if _, ok := validOutcomes[*ev.OutcomeStatus]; !ok {
			return ev, fmt.Errorf("invalid outcome_status: %q", *ev.OutcomeStatus)
		}
	}
	ev.SDK, err = decodeOptionalString("sdk", raw.SDK, 1, 64)
	if err != nil {
		return ev, err
	}

	return ev, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeRequiredString(name string, raw json.RawMessage, minLen, maxLen int) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("missing required field %q", name)
	}
	if isJSONNull(raw) {
		return "", fmt.Errorf("field %q must be a string, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("field %q must be a string", name)
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("invalid string field %q: %w", name, err)
	}
	n := utf8.RuneCountInString(s)
	if n < minLen || n > maxLen {
		return "", fmt.Errorf("field %q length %d outside [%d,%d]", name, n, minLen, maxLen)
	}
	return s, nil
}

func decodeOptionalString(name string, raw json.RawMessage, minLen, maxLen int) (*string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	s, err := decodeRequiredString(name, raw, minLen, maxLen)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func decodeRequiredInt(name string, raw json.RawMessage, minVal int64) (int64, error) {
	if len(raw) == 0 {
		return 0, fmt.Errorf("missing required field %q", name)
	}
	if isJSONNull(raw) {
		return 0, fmt.Errorf("field %q must be an integer, got null", name)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || strings.ContainsAny(trimmed, ".eE") {
		return 0, fmt.Errorf("field %q must be an integer", name)
	}
	var v int64
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return 0, fmt.Errorf("invalid integer field %q: %w", name, err)
	}
	if v < minVal {
		return 0, fmt.Errorf("field %q value %d < %d", name, v, minVal)
	}
	return v, nil
}

func decodeOptionalInt(name string, raw json.RawMessage, minVal int64) (*int64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	v, err := decodeRequiredInt(name, raw, minVal)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func decodeOptionalBool(name string, raw json.RawMessage) (*bool, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if isJSONNull(raw) {
		return nil, fmt.Errorf("field %q must be a boolean, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if !bytes.Equal(trimmed, []byte("true")) && !bytes.Equal(trimmed, []byte("false")) {
		return nil, fmt.Errorf("field %q must be a boolean", name)
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err != nil {
		return nil, fmt.Errorf("invalid boolean field %q: %w", name, err)
	}
	return &b, nil
}
