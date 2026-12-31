package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/intel"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	v1trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func strAttr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func intAttr(k string, v int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}}}
}

func TestServe_ProtobufAndJSON(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan serveAddrs, 1)
	errCh := make(chan error, 1)
	var stderr bytes.Buffer
	go func() {
		errCh <- serve(ctx, serveConfig{
			listenAddr:  "127.0.0.1:0",
			metricsAddr: "127.0.0.1:0",
			window:      24 * time.Hour,
			maxSeries:   100,
			intelOpts:   intel.Options{Offline: true},
		}, &stderr, ready)
	}()

	addrs := <-ready
	otlpURL := "http://" + addrs.otlp + "/v1/traces"
	metricsURL := "http://" + addrs.metrics + "/metrics"
	healthURL := "http://" + addrs.metrics + "/healthz"

	// 1. Health check
	resp, err := http.Get(healthURL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", resp.StatusCode)
	}

	// 2. Post gzipped OTLP Protobuf batch
	batch := &tracepb.ExportTraceServiceRequest{
		ResourceSpans: []*v1trace.ResourceSpans{{
			Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{
				strAttr("service.name", "billing-api"),
			}},
			ScopeSpans: []*v1trace.ScopeSpans{{
				Spans: []*v1trace.Span{{
					TraceId:         []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
					SpanId:          []byte{1, 2, 3, 4, 5, 6, 7, 8},
					EndTimeUnixNano: uint64(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC).UnixNano()),
					Name:            "chat gpt-4o",
					Attributes: []*commonpb.KeyValue{
						strAttr("gen_ai.operation.name", "chat"),
						strAttr("gen_ai.provider.name", "openai"),
						strAttr("gen_ai.request.model", "gpt-4o"),
						strAttr("gen_ai.agent.name", "invoice"),
						intAttr("gen_ai.usage.input_tokens", 1000),
						intAttr("gen_ai.usage.output_tokens", 200),
					},
				}},
			}},
		}},
	}
	pb, err := proto.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(pb)
	_ = gw.Close()

	req, _ := http.NewRequest(http.MethodPost, otlpURL, &gzBuf)
	req.Header.Set("Content-Type", protobufMediaType)
	req.Header.Set("Content-Encoding", "gzip")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for protobuf batch, got %d", resp.StatusCode)
	}

	// 3. Post OTLP JSON batch
	jsonBody := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"support-bot"}}]},"scopeSpans":[{"spans":[{"traceId":"0102030405060708090a0b0c0d0e0f10","spanId":"0102030405060709","endTimeUnixNano":"1798718400000000000","name":"chat","attributes":[{"key":"gen_ai.operation.name","value":{"stringValue":"chat"}},{"key":"gen_ai.provider.name","value":{"stringValue":"openai"}},{"key":"gen_ai.request.model","value":{"stringValue":"gpt-4o"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":"2000"}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":"300"}}]}]}]}]}`
	resp, err = http.Post(otlpURL, jsonMediaType, strings.NewReader(jsonBody))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for JSON batch, got %d", resp.StatusCode)
	}

	// 4. Scrape /metrics
	resp, err = http.Get(metricsURL)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /metrics, got %d", resp.StatusCode)
	}
	body := string(raw)
	for _, want := range []string{
		`ashline_genai_calls_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",status="ok"} 1`,
		`ashline_genai_calls_total{service="support-bot",agent="",model="gpt-4o",provider="openai",status="ok"} 1`,
		`ashline_genai_tokens_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai",type="input"} 1000`,
		`ashline_genai_tokens_total{service="support-bot",agent="",model="gpt-4o",provider="openai",type="input"} 2000`,
		`ashline_genai_cost_usd_total{service="billing-api",agent="invoice",model="gpt-4o",provider="openai"}`,
		`ashline_intel_pack_info{pack_version=`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output missing %q\n---\n%s", want, body)
		}
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("expected clean shutdown, got: %v", err)
	}
}
