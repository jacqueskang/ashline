package event

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// OTLPScopeName is the InstrumentationScope name emitted by Ashline SDKs.
	OTLPScopeName = "ashline"
	// OTLPMarkerAttr is the attribute key holding EventMarkerV1.
	OTLPMarkerAttr = "ashline.marker"
)

var (
	resourceSpansNeedle = []byte(`"resourceSpans"`)
	resourceLogsNeedle  = []byte(`"resourceLogs"`)
)

type otlpPayload struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
	ResourceLogs  []otlpResourceLogs  `json:"resourceLogs"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpResourceLogs struct {
	Resource  otlpResource    `json:"resource"`
	ScopeLogs []otlpScopeLogs `json:"scopeLogs"`
}

type otlpResource struct {
	Attributes []otlpKV `json:"attributes"`
}

type otlpScope struct {
	Name string `json:"name"`
}

type otlpScopeSpans struct {
	Scope otlpScope  `json:"scope"`
	Spans []otlpSpan `json:"spans"`
}

type otlpScopeLogs struct {
	Scope      otlpScope       `json:"scope"`
	LogRecords []otlpLogRecord `json:"logRecords"`
}

// OTLPParseOptions controls optional non-Ashline standard gen_ai.* parsing.
type OTLPParseOptions struct {
	// AllowGenericGenAI enables read-only scanning of third-party standard
	// gen_ai.* OTLP spans and logs without requiring Ashline markers.
	// Forbidden payload attributes (prompt/completion/messages) are ignored
	// in memory rather than rejecting the event.
	AllowGenericGenAI bool
	// FeatureAttr specifies an OTel attribute key to map to Event.Feature
	// before falling back to ashline.feature, gen_ai.agent.name, or
	// traceloop.workflow.name.
	FeatureAttr string
}

type otlpSpanStatus struct {
	Code otlpStatusCode `json:"code"`
}

type otlpStatusCode string

func (c *otlpStatusCode) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*c = ""
		return nil
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		*c = otlpStatusCode(strings.TrimSpace(str))
		return nil
	}
	*c = otlpStatusCode(s)
	return nil
}

func (c otlpStatusCode) isError() bool {
	switch strings.ToUpper(string(c)) {
	case "2", "STATUS_CODE_ERROR", "ERROR":
		return true
	default:
		return false
	}
}

// otlpSpan intentionally omits events and links so span event payloads are never decoded.
type otlpSpan struct {
	TraceID           string          `json:"traceId"`
	SpanID            string          `json:"spanId"`
	StartTimeUnixNano otlpUint64      `json:"startTimeUnixNano"`
	EndTimeUnixNano   otlpUint64      `json:"endTimeUnixNano"`
	Attributes        []otlpKV        `json:"attributes"`
	Status            *otlpSpanStatus `json:"status"`
}

type otlpLogRecord struct {
	TraceID              string      `json:"traceId"`
	SpanID               string      `json:"spanId"`
	TimeUnixNano         otlpUint64  `json:"timeUnixNano"`
	ObservedTimeUnixNano otlpUint64  `json:"observedTimeUnixNano"`
	Body                 *otlpAnyVal `json:"body"`
	Attributes           []otlpKV    `json:"attributes"`
}

type otlpKV struct {
	Key   string     `json:"key"`
	Value otlpAnyVal `json:"value"`
}

type otlpAnyVal struct {
	StringValue *string    `json:"stringValue"`
	IntValue    *otlpInt64 `json:"intValue"`
	BoolValue   *bool      `json:"boolValue"`
}

type otlpInt64 int64

func (v *otlpInt64) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		return errors.New("empty intValue")
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		n, err := strconv.ParseInt(strings.TrimSpace(str), 10, 64)
		if err != nil {
			return err
		}
		*v = otlpInt64(n)
		return nil
	}
	if strings.ContainsAny(s, ".eE") {
		return fmt.Errorf("non-integer intValue: %s", s)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*v = otlpInt64(n)
	return nil
}

type otlpUint64 uint64

func (v *otlpUint64) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*v = 0
		return nil
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		str = strings.TrimSpace(str)
		if str == "" {
			*v = 0
			return nil
		}
		n, err := strconv.ParseUint(str, 10, 64)
		if err != nil {
			return err
		}
		*v = otlpUint64(n)
		return nil
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return err
	}
	*v = otlpUint64(n)
	return nil
}

func isOTLPLine(trimmed []byte) bool {
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	return bytes.Contains(trimmed, resourceSpansNeedle) || bytes.Contains(trimmed, resourceLogsNeedle)
}

// ParseOTLPLine decodes a single OTLP JSON NDJSON line (resourceSpans or
// resourceLogs), strictly accepting only Ashline-emitted telemetry identified
// by scope.name == "ashline" or attribute ashline.marker == "event.v1" (plus
// OTel Collector filelog records whose body.stringValue is an Ashline event.v1
// JSON line). Non-Ashline spans/logs (including third-party GenAI OTel probes)
// are counted as ignored and never processed.
func ParseOTLPLine(line []byte) (events []Event, skipped int, ignored int) {
	return ParseOTLPLineWithOptions(line, OTLPParseOptions{})
}

// ParseOTLPLineWithOptions decodes a single OTLP JSON NDJSON line with optional
// read-only support for third-party standard gen_ai.* telemetry.
func ParseOTLPLineWithOptions(line []byte, opts OTLPParseOptions) (events []Event, skipped int, ignored int) {
	events, skipped, ignored, _, _ = parseOTLPLineDetailed(line, opts)
	return events, skipped, ignored
}

func parseOTLPLineDetailed(line []byte, opts OTLPParseOptions) (events []Event, skipped int, ignored int, ashlineCount int, genericCount int) {
	var payload otlpPayload
	if err := json.Unmarshal(line, &payload); err != nil {
		if LooksLikeAshline(line) {
			return nil, 1, 0, 0, 0
		}
		return nil, 0, 1, 0, 0
	}

	if len(payload.ResourceSpans) == 0 && len(payload.ResourceLogs) == 0 {
		return nil, 0, 1, 0, 0
	}

	for _, rs := range payload.ResourceSpans {
		resAttrs := indexOTLPAttrs(rs.Resource.Attributes)
		for _, ss := range rs.ScopeSpans {
			for _, sp := range ss.Spans {
				attrs, hasForbidden := indexAndCheckOTLPAttrs(sp.Attributes)
				isAshline := isAshlineOTLP(ss.Scope.Name, attrs)
				if !isAshline {
					if !opts.AllowGenericGenAI || !isGenericGenAICandidate(attrs) {
						ignored++
						continue
					}
				} else if hasForbidden {
					skipped++
					continue
				}
				ev, err := buildEventFromOTLP(attrs, resAttrs, sp.TraceID, sp.SpanID, uint64(sp.StartTimeUnixNano), uint64(sp.EndTimeUnixNano), sp.Status, isAshline, opts)
				if err != nil {
					if isAshline {
						skipped++
					} else {
						ignored++
					}
					continue
				}
				events = append(events, ev)
				if isAshline {
					ashlineCount++
				} else {
					genericCount++
				}
			}
		}
	}

	for _, rl := range payload.ResourceLogs {
		resAttrs := indexOTLPAttrs(rl.Resource.Attributes)
		for _, sl := range rl.ScopeLogs {
			for _, lr := range sl.LogRecords {
				// Support OTel Collector filelog receiver wrapping an Ashline JSONL line in body.stringValue.
				if lr.Body != nil && lr.Body.StringValue != nil {
					rawBody := bytes.TrimSpace([]byte(*lr.Body.StringValue))
					if len(rawBody) > 0 && rawBody[0] == '{' && LooksLikeAshline(rawBody) {
						ev, err := ParseLine(rawBody)
						if err != nil {
							skipped++
						} else {
							events = append(events, ev)
							ashlineCount++
						}
						continue
					}
				}

				attrs, hasForbidden := indexAndCheckOTLPAttrs(lr.Attributes)
				isAshline := isAshlineOTLP(sl.Scope.Name, attrs)
				if !isAshline {
					if !opts.AllowGenericGenAI || !isGenericGenAICandidate(attrs) {
						ignored++
						continue
					}
				} else if hasForbidden {
					skipped++
					continue
				}
				tsNano := uint64(lr.TimeUnixNano)
				if tsNano == 0 {
					tsNano = uint64(lr.ObservedTimeUnixNano)
				}
				ev, err := buildEventFromOTLP(attrs, resAttrs, lr.TraceID, lr.SpanID, 0, tsNano, nil, isAshline, opts)
				if err != nil {
					if isAshline {
						skipped++
					} else {
						ignored++
					}
					continue
				}
				events = append(events, ev)
				if isAshline {
					ashlineCount++
				} else {
					genericCount++
				}
			}
		}
	}

	return events, skipped, ignored, ashlineCount, genericCount
}
