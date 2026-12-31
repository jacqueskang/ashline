package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/render"
	traceexportpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func TestCaptureReportsAfterShutdown(t *testing.T) {
	const pricing = `{"schema_version":"1","pack_version":"fixture","generated_at":"2026-12-30T00:00:00Z","currency":"USD","models":{"gpt-4.1":{"provider":"openai","tier":"mid","input_per_1m":2,"output_per_1m":8}}}`
	s := reportSettings{
		groupBy:          analyze.GroupByAgentModel,
		format:           render.FormatJSON,
		providerFallback: "openai",
		intelOptions:     intel.Options{FilePath: writeFile(t, t.TempDir(), "prices.json", pricing)},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout bytes.Buffer
	stderr := &captureLog{ready: make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- capture(ctx, 0, s, &stdout, stderr) }()

	var endpoint string
	select {
	case endpoint = <-stderr.ready:
	case err := <-done:
		t.Fatalf("capture stopped during startup: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("capture startup timed out")
	}

	parent := captureSpan(1, nil,
		captureString("gen_ai.operation.name", "chat"),
		captureString("gen_ai.provider.name", "openai"),
		captureString("gen_ai.request.model", "gpt-4.1"),
	)
	child := captureSpan(2, parent.SpanId,
		captureString("gen_ai.agent.name", "worker"),
		captureString("gen_ai.input.messages", "private prompt"),
		captureInt("gen_ai.usage.input_tokens", 100),
		captureInt("gen_ai.usage.output_tokens", 25),
	)
	direct := captureSpan(3, nil,
		captureString("gen_ai.operation.name", "chat"),
		captureString("gen_ai.agent.name", "worker"),
		captureString("gen_ai.provider.name", "openai"),
		captureString("gen_ai.request.model", "gpt-4.1"),
		captureInt("gen_ai.usage.input_tokens", 100),
		captureInt("gen_ai.usage.output_tokens", 25),
	)
	fallback := captureSpan(4, nil,
		captureString("gen_ai.operation.name", "chat"),
		captureString("gen_ai.agent.name", "worker"),
		captureString("gen_ai.request.model", "gpt-4.1"),
		captureInt("gen_ai.usage.input_tokens", 100),
		captureInt("gen_ai.usage.output_tokens", 25),
	)
	for i, span := range []*tracepb.Span{child, parent, direct, direct, fallback, fallback} {
		var encoding string
		body := captureBatch(t, span)
		if i == 0 {
			encoding = "gzip"
			body = gzipCaptureBatch(t, body)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", protobufMediaType)
		req.Header.Set("Content-Encoding", encoding)
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		responseBody, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != protobufMediaType {
			t.Fatalf("invalid OTLP response %d: %v", resp.StatusCode, err)
		}
		if err := proto.Unmarshal(responseBody, &traceexportpb.ExportTraceServiceResponse{}); err != nil {
			t.Fatalf("invalid response body: %v", err)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("capture shutdown timed out")
	}
	var report analyze.Report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid report JSON: %v", err)
	}
	if report.Totals.Calls != 3 || report.Totals.TokensIn != 300 || report.Totals.TokensOut != 75 ||
		report.Totals.PricedCalls != 3 || report.DuplicatesSkipped != 2 {
		t.Fatalf("unexpected report totals: %+v, duplicates: %d", report.Totals, report.DuplicatesSkipped)
	}
	if len(report.Rows) != 1 || report.Rows[0].Agent != "worker" || report.Rows[0].Provider != "openai" ||
		report.Totals.EstCostUSD == nil || *report.Totals.EstCostUSD <= 0 {
		t.Fatalf("unexpected attributed report: %+v", report.Rows)
	}
	if !strings.Contains(stderr.String(), "receiving traces") ||
		!strings.Contains(stderr.String(), "received 5 spans with token usage") ||
		!strings.Contains(stderr.String(), "provider fallback openai used for 1 call") {
		t.Fatalf("unexpected capture diagnostics: %s", stderr.String())
	}
	if strings.Contains(stdout.String()+stderr.String(), "private prompt") {
		t.Fatal("span content leaked into output")
	}
}

func TestCaptureProgressUpdatesOnlyForNewUsage(t *testing.T) {
	var out bytes.Buffer
	connected := captureProgress{received: true}
	one := captureProgress{received: true, usageSpans: 1}
	two := captureProgress{received: true, usageSpans: 2}
	writeCaptureProgress(&out, captureProgress{}, connected, true)
	writeCaptureProgress(&out, connected, connected, true)
	writeCaptureProgress(&out, connected, one, true)
	writeCaptureProgress(&out, one, one, true)
	writeCaptureProgress(&out, one, two, true)
	want := "ashline capture: receiving traces\n" +
		"\rashline capture: received 1 span with token usage" +
		"\rashline capture: received 2 spans with token usage"
	if out.String() != want {
		t.Fatalf("progress = %q, want %q", out.String(), want)
	}
}

type captureLog struct {
	bytes.Buffer
	ready chan string
}

func (l *captureLog) Write(p []byte) (int, error) {
	if _, endpoint, ok := strings.Cut(string(p), "waiting for OTLP/HTTP Protobuf traces at "); ok {
		l.ready <- strings.TrimSpace(endpoint)
	}
	return l.Buffer.Write(p)
}

func TestCaptureReceiverErrors(t *testing.T) {
	r := newCaptureReceiver("test", "", func(event.Event) { t.Error("unexpected accepted event") })
	tests := []struct {
		name, method, path, mediaType, encoding string
		body                                    []byte
		want                                    int
	}{
		{"path", http.MethodPost, "/v1/logs", protobufMediaType, "", nil, http.StatusNotFound},
		{"method", http.MethodGet, capturePath, protobufMediaType, "", nil, http.StatusMethodNotAllowed},
		{"media type", http.MethodPost, capturePath, "application/json", "", nil, http.StatusUnsupportedMediaType},
		{"encoding", http.MethodPost, capturePath, protobufMediaType, "br", nil, http.StatusUnsupportedMediaType},
		{"malformed protobuf", http.MethodPost, capturePath, protobufMediaType, "", []byte{0xff}, http.StatusBadRequest},
		{"oversized raw", http.MethodPost, capturePath, protobufMediaType, "", make([]byte, event.MaxLineBytes+1), http.StatusRequestEntityTooLarge},
		{"oversized gzip", http.MethodPost, capturePath, protobufMediaType, "gzip", gzipCaptureBatch(t, make([]byte, event.MaxLineBytes+1)), http.StatusRequestEntityTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.mediaType)
			req.Header.Set("Content-Encoding", tc.encoding)
			resp := httptest.NewRecorder()
			r.ServeHTTP(resp, req)
			if resp.Code != tc.want {
				t.Fatalf("status = %d, want %d", resp.Code, tc.want)
			}
		})
	}
}

func TestCaptureDiagnostics(t *testing.T) {
	tests := []struct {
		name string
		span *tracepb.Span
		want string
	}{
		{"no spans", nil, "received no trace spans"},
		{"no GenAI inference", captureSpan(1, nil), "found no GenAI inference spans"},
		{"no token usage", captureSpan(1, nil, captureString("gen_ai.operation.name", "chat")), "none had usable token counts"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureReceiver("test", "", func(event.Event) { t.Error("unexpected accepted event") })
			if tc.span != nil {
				req := httptest.NewRequest(http.MethodPost, capturePath, bytes.NewReader(captureBatch(t, tc.span)))
				req.Header.Set("Content-Type", protobufMediaType)
				r.ServeHTTP(httptest.NewRecorder(), req)
			}
			var stderr bytes.Buffer
			summary, received, inference := r.finish()
			reportCaptureDiagnostics(&stderr, summary, received, inference)
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("diagnostic = %q, want %q", stderr.String(), tc.want)
			}
		})
	}
}

func captureBatch(t *testing.T, spans ...*tracepb.Span) []byte {
	t.Helper()
	body, err := proto.Marshal(&traceexportpb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{
			Resource: &resourcepb.Resource{
				Attributes: []*commonpb.KeyValue{captureString("service.name", "test-service")},
			},
			ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func gzipCaptureBatch(t *testing.T, body []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func captureSpan(id byte, parentID []byte, attrs ...*commonpb.KeyValue) *tracepb.Span {
	return &tracepb.Span{
		TraceId:         []byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		SpanId:          []byte{id, 0, 0, 0, 0, 0, 0, 0},
		ParentSpanId:    parentID,
		EndTimeUnixNano: uint64(time.Unix(1750000000, 0).UnixNano()),
		Attributes:      attrs,
	}
}

func captureString(key, value string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}}
}

func captureInt(key string, value int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: value}}}
}
