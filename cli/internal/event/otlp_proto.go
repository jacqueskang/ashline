package event

import (
	"encoding/hex"
	"encoding/json"
	"strconv"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

// ScanResourceSpans feeds a decoded OTLP Protobuf export into the same
// scanner used for OTLP JSON archives, including cross-batch attribution.
func (s *Scanner) ScanResourceSpans(resources []*tracepb.ResourceSpans) {
	for _, resource := range resources {
		resourceAttrs := indexProtoAttrs(resource.GetResource().GetAttributes())
		service := resourceAttrs.firstString("service.name")
		for _, scope := range resource.GetScopeSpans() {
			for _, span := range scope.GetSpans() {
				metadata := otlpSpan{
					TraceID:   hex.EncodeToString(span.GetTraceId()),
					SpanID:    hex.EncodeToString(span.GetSpanId()),
					ParentID:  hex.EncodeToString(span.GetParentSpanId()),
					StartTime: strconv.AppendUint(nil, span.GetStartTimeUnixNano(), 10),
					EndTime:   strconv.AppendUint(nil, span.GetEndTimeUnixNano(), 10),
				}
				if span.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR {
					metadata.Status.Code = json.RawMessage("2")
				}
				s.observeOTLPSpan(scope.GetScope().GetName(), metadata, indexProtoAttrs(span.GetAttributes()), resourceAttrs, service)
			}
		}
	}
}

// Adapt scalar values only when the shared converter asks for a metadata key.
// Span names, events, links, and unrelated attribute values are never used.
func indexProtoAttrs(kvs []*commonpb.KeyValue) otlpAttributes {
	values := make(map[string]*commonpb.AnyValue, len(kvs))
	for _, attr := range kvs {
		values[attr.GetKey()] = attr.GetValue()
	}
	return func(key string) (json.RawMessage, bool) {
		value, present := values[key]
		if !present {
			return nil, false
		}
		switch v := value.GetValue().(type) {
		case *commonpb.AnyValue_StringValue:
			encoded, _ := json.Marshal(struct {
				String string `json:"stringValue"`
			}{v.StringValue})
			return encoded, true
		case *commonpb.AnyValue_IntValue:
			encoded := strconv.AppendInt([]byte(`{"intValue":`), v.IntValue, 10)
			return append(encoded, '}'), true
		case *commonpb.AnyValue_BoolValue:
			encoded := strconv.AppendBool([]byte(`{"boolValue":`), v.BoolValue)
			return append(encoded, '}'), true
		default:
			return nil, true
		}
	}
}
