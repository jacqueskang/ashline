package event

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

var resourceSpansNeedle = []byte(`"resourceSpans"`)

type otlpPayload struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource struct {
		Attributes []otlpKV `json:"attributes"`
	} `json:"resource"`
	ScopeSpans []struct {
		Scope struct {
			Name string `json:"name"`
		} `json:"scope"`
		Spans []otlpSpan `json:"spans"`
	} `json:"scopeSpans"`
}

// Omit events and links. Attribute values are decoded only when used by the
// conversion, so an unrelated attribute with an incompatible type is harmless.
type otlpSpan struct {
	ParentID   string          `json:"parentSpanId"`
	TraceID    string          `json:"traceId"`
	SpanID     string          `json:"spanId"`
	StartTime  json.RawMessage `json:"startTimeUnixNano"`
	EndTime    json.RawMessage `json:"endTimeUnixNano"`
	Attributes []otlpKV        `json:"attributes"`
	Status     struct {
		Code json.RawMessage `json:"code"`
	} `json:"status"`
}

func (s otlpSpan) isError() bool {
	code := strings.Trim(strings.ToUpper(string(s.Status.Code)), `" `)
	return code == "2" || code == "STATUS_CODE_ERROR" || code == "ERROR"
}

type otlpKV struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

type otlpAttributes map[string]json.RawMessage

func indexOTLPAttrs(kvs []otlpKV) otlpAttributes {
	values := make(otlpAttributes, len(kvs))
	for _, attr := range kvs {
		values[attr.Key] = attr.Value
	}
	return values
}

func (attrs otlpAttributes) firstString(keys ...string) string {
	for _, key := range keys {
		raw, present := attrs[key]
		if !present {
			continue
		}
		var value struct {
			String *string `json:"stringValue"`
		}
		if json.Unmarshal(raw, &value) == nil && value.String != nil && strings.TrimSpace(*value.String) != "" {
			return *value.String
		}
	}
	return ""
}

func (attrs otlpAttributes) stringValue(maxLen int, keys ...string) *string {
	s := attrs.firstString(keys...)
	if !validLen(s, 1, maxLen) {
		return nil
	}
	return &s
}

func (attrs otlpAttributes) firstNonNegativeInt(keys ...string) (*int64, error) {
	for _, key := range keys {
		raw, present := attrs[key]
		if !present {
			continue
		}
		var value struct {
			Int json.RawMessage `json:"intValue"`
		}
		if json.Unmarshal(raw, &value) != nil {
			return nil, errors.New("invalid integer attribute")
		}
		n, err := parseOTLPInteger(value.Int)
		if err != nil || n < 0 {
			return nil, errors.New("invalid non-negative integer attribute")
		}
		return &n, nil
	}
	return nil, nil
}

func (attrs otlpAttributes) optionalBool(key string) (*bool, error) {
	raw, present := attrs[key]
	if !present {
		return nil, nil
	}
	var value struct {
		Bool *bool `json:"boolValue"`
	}
	if json.Unmarshal(raw, &value) != nil || value.Bool == nil {
		return nil, errors.New("invalid boolean attribute")
	}
	return value.Bool, nil
}

func parseOTLPInteger(raw json.RawMessage) (int64, error) {
	s := strings.TrimSpace(string(raw))
	if strings.HasPrefix(s, `"`) {
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, err
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

func hasResourceSpans(line []byte) bool {
	return bytes.Contains(line, resourceSpansNeedle)
}

// parseOTLPLine consumes a single trace batch. It returns false when the
// resourceSpans key is nested inside an application-specific envelope.
func (s *Scanner) parseOTLPLine(line []byte) bool {
	var payload otlpPayload
	if err := json.Unmarshal(line, &payload); err != nil {
		s.stats.SkippedLines++
		return true
	}
	if payload.ResourceSpans == nil {
		return false
	}
	for _, resource := range payload.ResourceSpans {
		resourceAttrs := indexOTLPAttrs(resource.Resource.Attributes)
		service := resourceAttrs.firstString("service.name")
		for _, scope := range resource.ScopeSpans {
			// The retired SDK exported a private OTLP format under this scope.
			if scope.Scope.Name == "ashline" {
				s.stats.IgnoredLines += len(scope.Spans)
				continue
			}
			for _, span := range scope.Spans {
				attrs := indexOTLPAttrs(span.Attributes)
				if s.inherit.observe(s, span, attrs, resourceAttrs, service) {
					continue
				}
				if !isInferenceSpan(attrs) {
					s.stats.IgnoredLines++
					continue
				}
				s.convertSpan(span, attrs, resourceAttrs)
			}
		}
	}
	return true
}

func (s *Scanner) convertSpan(span otlpSpan, attrs, resourceAttrs otlpAttributes) (Event, bool) {
	ev, err := buildEventFromOTLP(span, attrs, resourceAttrs)
	if err != nil {
		s.recordInvalidSpan(err)
		return Event{}, false
	}
	s.emitEvent(ev)
	return ev, true
}

func (s *Scanner) recordInvalidSpan(err error) {
	s.stats.SkippedLines++
	if errors.Is(err, errMissingUsage) {
		s.stats.MissingUsageSpans++
	}
}
