package main

import (
	"compress/gzip"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"

	"github.com/jacqueskang/ashline/cli/internal/event"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	capturePath       = "/v1/traces"
	protobufMediaType = "application/x-protobuf"
)

type captureReceiver struct {
	mu               sync.Mutex
	scanner          *event.Scanner
	summary          streamSummary
	finished         bool
	fallbackProvider string
	fallbackCalls    int
}

func newCaptureReceiver(source, providerFallback string, emit func(event.Event)) *captureReceiver {
	r := &captureReceiver{summary: streamSummary{Source: source}}
	deduper := newIDDeduper()
	r.scanner = event.NewScanner(providerFallback, func(ev event.Event) {
		if deduper.Seen(ev.EventID) {
			r.summary.DuplicatesSkipped++
			return
		}
		r.summary.MatchedSpans++
		if ev.UsedProviderFallback {
			r.fallbackProvider = ev.Provider
			r.fallbackCalls++
		}
		emit(ev)
	})
	return r
}

type captureProgress struct {
	received   bool
	usageSpans int
}

func (r *captureReceiver) progress() captureProgress {
	r.mu.Lock()
	defer r.mu.Unlock()
	received, _ := r.scanner.SpanCounts()
	return captureProgress{received: received > 0, usageSpans: r.scanner.UsageSpanCount()}
}

func (r *captureReceiver) finish() (summary streamSummary, received, inference int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finished = true
	r.summary.setScanStats(r.scanner.Finish())
	received, inference = r.scanner.SpanCounts()
	return r.summary, received, inference
}

func (r *captureReceiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != capturePath {
		writeCaptureError(w, http.StatusNotFound, "OTLP trace endpoint is /v1/traces")
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeCaptureError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	mediaType, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || mediaType != protobufMediaType {
		writeCaptureError(w, http.StatusUnsupportedMediaType, "OTLP/HTTP Protobuf required")
		return
	}

	body, code := readCaptureBody(w, req)
	if code != 0 {
		writeCaptureError(w, code, http.StatusText(code))
		return
	}
	var batch tracepb.ExportTraceServiceRequest
	if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &batch); err != nil {
		writeCaptureError(w, http.StatusBadRequest, "invalid OTLP trace request")
		return
	}

	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		writeCaptureError(w, http.StatusServiceUnavailable, "capture ended")
		return
	}
	r.scanner.ScanResourceSpans(batch.GetResourceSpans())
	r.mu.Unlock()

	// An empty Protobuf message is the full-success ExportTraceServiceResponse.
	w.Header().Set("Content-Type", protobufMediaType)
	w.WriteHeader(http.StatusOK)
}

func readCaptureBody(w http.ResponseWriter, req *http.Request) ([]byte, int) {
	const maxBytes = event.MaxLineBytes
	wire := http.MaxBytesReader(w, req.Body, maxBytes)
	defer wire.Close()

	var reader io.Reader = wire
	switch req.Header.Get("Content-Encoding") {
	case "", "identity":
	case "gzip":
		gz, err := gzip.NewReader(wire)
		if err != nil {
			return nil, captureReadErrorCode(err)
		}
		defer gz.Close()
		reader = gz
	default:
		return nil, http.StatusUnsupportedMediaType
	}

	body, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, captureReadErrorCode(err)
	}
	if len(body) > maxBytes {
		return nil, http.StatusRequestEntityTooLarge
	}
	return body, 0
}

func captureReadErrorCode(err error) int {
	var oversized *http.MaxBytesError
	if errors.As(err, &oversized) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func writeCaptureError(w http.ResponseWriter, code int, message string) {
	body, _ := proto.Marshal(&status.Status{Message: message})
	w.Header().Set("Content-Type", protobufMediaType)
	w.WriteHeader(code)
	_, _ = w.Write(body)
}
