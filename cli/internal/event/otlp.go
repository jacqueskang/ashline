package event

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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

	forbiddenOTLPKeys = map[string]struct{}{
		"prompt":                 {},
		"response":               {},
		"messages":               {},
		"input":                  {},
		"choices":                {},
		"content":                {},
		"headers":                {},
		"api_key":                {},
		"authorization":          {},
		"gen_ai.prompt":          {},
		"gen_ai.completion":      {},
		"gen_ai.input.messages":  {},
		"gen_ai.output.messages": {},
		"ai.prompt":              {},
		"ai.response.text":       {},
	}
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
				ev, err := buildEventFromOTLP(attrs, resAttrs, "", "", 0, tsNano, nil, isAshline, opts)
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

var nonLLMGenAIOperations = map[string]struct{}{
	"execute_tool": {},
	"invoke_agent": {},
	"create_agent": {},
	"retrieval":    {},
	"workflow":     {},
	"chain":        {},
	"task":         {},
}

func isGenericGenAICandidate(attrs map[string]otlpAnyVal) bool {
	if len(attrs) == 0 {
		return false
	}
	if op := strings.ToLower(strings.TrimSpace(firstOTLPString(attrs, "gen_ai.operation.name"))); op != "" {
		if _, skip := nonLLMGenAIOperations[op]; skip {
			return false
		}
	}
	if firstOTLPString(attrs, "gen_ai.provider.name", "gen_ai.system") == "" {
		return false
	}
	if firstOTLPString(attrs, "gen_ai.response.model", "gen_ai.request.model") == "" {
		return false
	}
	for _, k := range []string{
		"gen_ai.usage.input_tokens",
		"gen_ai.usage.prompt_tokens",
		"gen_ai.usage.output_tokens",
		"gen_ai.usage.completion_tokens",
	} {
		if _, ok := attrs[k]; ok {
			return true
		}
	}
	return false
}

func normalizeGenAIProvider(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "gcp.vertex_ai", "vertex_ai":
		return "vertex"
	case "aws.bedrock":
		return "bedrock"
	case "azure.ai.openai", "azure_openai":
		return "azure"
	case "google_genai", "gemini":
		return "google"
	default:
		return p
	}
}

func isAshlineOTLP(scopeName string, attrs map[string]otlpAnyVal) bool {
	if scopeName == OTLPScopeName {
		return true
	}
	if _, ok := attrs[OTLPMarkerAttr]; ok {
		return true
	}
	return false
}

func indexOTLPAttrs(kvs []otlpKV) map[string]otlpAnyVal {
	if len(kvs) == 0 {
		return nil
	}
	m := make(map[string]otlpAnyVal, len(kvs))
	for _, kv := range kvs {
		m[kv.Key] = kv.Value
	}
	return m
}

func indexAndCheckOTLPAttrs(kvs []otlpKV) (map[string]otlpAnyVal, bool) {
	if len(kvs) == 0 {
		return nil, false
	}
	m := make(map[string]otlpAnyVal, len(kvs))
	hasForbidden := false
	for _, kv := range kvs {
		if _, bad := forbiddenOTLPKeys[kv.Key]; bad {
			hasForbidden = true
		}
		m[kv.Key] = kv.Value
	}
	return m, hasForbidden
}

func buildEventFromOTLP(attrs, resAttrs map[string]otlpAnyVal, traceID, spanID string, startNano, endNano uint64, spanStatus *otlpSpanStatus, isAshline bool, opts OTLPParseOptions) (Event, error) {
	var ev Event
	ev.SchemaVersion = SchemaVersionV1

	if markerVal, ok := attrs[OTLPMarkerAttr]; ok {
		s, ok := asOTLPString(markerVal)
		if !ok || s != EventMarkerV1 {
			return ev, fmt.Errorf("unsupported %s", OTLPMarkerAttr)
		}
	}

	eventID, ok := asOTLPString(attrs["ashline.event_id"])
	if !ok {
		if traceID != "" && spanID != "" {
			eventID = traceID + ":" + spanID
		}
	}
	if !validLen(eventID, 1, 128) {
		return ev, errors.New("missing or invalid event_id")
	}
	ev.EventID = eventID

	tsNano := endNano
	if tsNano == 0 {
		tsNano = startNano
	}
	if tsNano == 0 {
		return ev, errors.New("missing timestamp")
	}
	ev.TS = time.Unix(0, int64(tsNano)).UTC()

	appID := firstOTLPString(attrs, "ashline.app_id")
	if appID == "" {
		appID = firstOTLPString(resAttrs, "service.name")
	}
	if appID == "" {
		appID = "default"
	}
	if !validLen(appID, 1, 128) {
		return ev, errors.New("invalid app_id")
	}
	ev.AppID = appID

	var provider string
	if isAshline {
		provider = firstOTLPString(attrs, "gen_ai.provider.name", "ashline.provider")
	} else {
		provider = normalizeGenAIProvider(firstOTLPString(attrs, "gen_ai.provider.name", "gen_ai.system", "ashline.provider"))
	}
	if !validLen(provider, 1, 64) || !providerPattern.MatchString(provider) {
		return ev, errors.New("missing or invalid provider")
	}
	ev.Provider = provider

	var model string
	if isAshline {
		model = firstOTLPString(attrs, "gen_ai.response.model", "ashline.model")
	} else {
		model = firstOTLPString(attrs, "gen_ai.response.model", "gen_ai.request.model", "ashline.model")
	}
	if !validLen(model, 1, 128) {
		return ev, errors.New("missing or invalid model")
	}
	ev.Model = model

	var tokensIn, tokensOut int64
	var err error
	if isAshline {
		tokensIn, err = reqOTLPNonNegInt(attrs, "gen_ai.usage.input_tokens")
		if err != nil {
			return ev, err
		}
		tokensOut, err = reqOTLPNonNegInt(attrs, "gen_ai.usage.output_tokens")
		if err != nil {
			return ev, err
		}
	} else {
		ti, err := firstOTLPNonNegInt(attrs, "gen_ai.usage.input_tokens", "gen_ai.usage.prompt_tokens")
		if err != nil {
			return ev, err
		}
		to, err := firstOTLPNonNegInt(attrs, "gen_ai.usage.output_tokens", "gen_ai.usage.completion_tokens")
		if err != nil {
			return ev, err
		}
		if ti == nil && to == nil {
			return ev, errors.New("missing gen_ai usage tokens")
		}
		if ti != nil {
			tokensIn = *ti
		}
		if to != nil {
			tokensOut = *to
		}
	}
	ev.TokensIn = tokensIn
	ev.TokensOut = tokensOut

	if ev.TokensCached, err = optOTLPNonNegInt(attrs, "gen_ai.usage.cache_read.input_tokens"); err != nil {
		return ev, err
	}
	if ev.TokensCacheWrite, err = optOTLPNonNegInt(attrs, "gen_ai.usage.cache_creation.input_tokens"); err != nil {
		return ev, err
	}
	ev.TokensReasoning, err = firstOTLPNonNegInt(attrs, "gen_ai.usage.reasoning_tokens", "ashline.tokens_reasoning")
	if err != nil {
		return ev, err
	}
	ev.ReasoningEffort = firstOTLPStringOpt(attrs, 32, "gen_ai.request.reasoning_effort", "ashline.reasoning_effort")
	ev.UsesTools, err = optOTLPBool(attrs, "ashline.uses_tools")
	if err != nil {
		return ev, err
	}
	ev.UsesStructuredOutput, err = optOTLPBool(attrs, "ashline.uses_structured_output")
	if err != nil {
		return ev, err
	}

	if opts.FeatureAttr != "" {
		ev.Feature = optOTLPString(attrs, opts.FeatureAttr, 128)
	}
	if ev.Feature == nil {
		ev.Feature = optOTLPString(attrs, "ashline.feature", 128)
	}
	if ev.Feature == nil && !isAshline {
		ev.Feature = firstOTLPStringOpt(attrs, 128, "gen_ai.agent.name", "traceloop.workflow.name")
	}
	ev.Team = optOTLPString(attrs, "ashline.team", 128)
	ev.Env = optOTLPString(attrs, "ashline.env", 64)
	if ev.Env == nil {
		if v := firstOTLPString(resAttrs, "deployment.environment.name", "deployment.environment"); validLen(v, 1, 64) {
			ev.Env = &v
		}
	}
	ev.SessionID = optOTLPString(attrs, "ashline.session_id", 128)

	if ev.LatencyMS, err = optOTLPNonNegInt(attrs, "ashline.latency_ms"); err != nil {
		return ev, err
	}
	if ev.LatencyMS == nil && startNano > 0 && endNano >= startNano {
		lat := int64((endNano - startNano) / 1_000_000)
		ev.LatencyMS = &lat
	}

	var sc *int64
	if isAshline {
		sc, err = optOTLPNonNegInt(attrs, "ashline.status_code")
	} else {
		sc, err = firstOTLPNonNegInt(attrs, "ashline.status_code", "http.response.status_code")
	}
	if err != nil {
		return ev, err
	} else if sc != nil {
		if *sc > 599 {
			return ev, errors.New("status_code out of range")
		}
		v := int(*sc)
		ev.StatusCode = &v
	}

	if ev.RetryCount, err = optOTLPNonNegInt(attrs, "ashline.retry_count"); err != nil {
		return ev, err
	}
	if bv, ok := attrs["ashline.is_stream"]; ok && bv.BoolValue != nil {
		b := *bv.BoolValue
		ev.IsStream = &b
	}
	if outcome := optOTLPString(attrs, "ashline.outcome_status", 32); outcome != nil {
		if _, ok := validOutcomes[*outcome]; !ok {
			return ev, errors.New("invalid outcome_status")
		}
		ev.OutcomeStatus = outcome
	} else if !isAshline {
		if (spanStatus != nil && spanStatus.Code.isError()) || firstOTLPString(attrs, "error.type") != "" {
			errStatus := "error"
			ev.OutcomeStatus = &errStatus
		}
	}
	ev.SDK = optOTLPString(attrs, "ashline.sdk", 64)

	return ev, nil
}

func asOTLPString(v otlpAnyVal) (string, bool) {
	if v.StringValue == nil {
		return "", false
	}
	return *v.StringValue, true
}

func firstOTLPString(attrs map[string]otlpAnyVal, keys ...string) string {
	for _, k := range keys {
		if v, ok := attrs[k]; ok {
			if s, ok := asOTLPString(v); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func optOTLPString(attrs map[string]otlpAnyVal, key string, maxLen int) *string {
	s := firstOTLPString(attrs, key)
	if !validLen(s, 1, maxLen) {
		return nil
	}
	return &s
}

func reqOTLPNonNegInt(attrs map[string]otlpAnyVal, key string) (int64, error) {
	v, ok := attrs[key]
	if !ok || v.IntValue == nil {
		return 0, fmt.Errorf("missing %s", key)
	}
	n := int64(*v.IntValue)
	if n < 0 {
		return 0, fmt.Errorf("negative %s", key)
	}
	return n, nil
}

func optOTLPNonNegInt(attrs map[string]otlpAnyVal, key string) (*int64, error) {
	v, ok := attrs[key]
	if !ok {
		return nil, nil
	}
	if v.IntValue == nil {
		return nil, fmt.Errorf("invalid %s", key)
	}
	n := int64(*v.IntValue)
	if n < 0 {
		return nil, fmt.Errorf("negative %s", key)
	}
	return &n, nil
}

func firstOTLPNonNegInt(attrs map[string]otlpAnyVal, keys ...string) (*int64, error) {
	for _, key := range keys {
		if _, ok := attrs[key]; ok {
			return optOTLPNonNegInt(attrs, key)
		}
	}
	return nil, nil
}

func firstOTLPStringOpt(attrs map[string]otlpAnyVal, maxLen int, keys ...string) *string {
	for _, key := range keys {
		if value := optOTLPString(attrs, key, maxLen); value != nil {
			return value
		}
	}
	return nil
}

func optOTLPBool(attrs map[string]otlpAnyVal, key string) (*bool, error) {
	value, ok := attrs[key]
	if !ok {
		return nil, nil
	}
	if value.BoolValue == nil {
		return nil, fmt.Errorf("invalid %s", key)
	}
	b := *value.BoolValue
	return &b, nil
}

func validLen(s string, minLen, maxLen int) bool {
	n := utf8.RuneCountInString(s)
	return n >= minLen && n <= maxLen
}
