package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/metrics"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

const (
	jsonMediaType        = "application/json"
	prometheusMediaType  = "text/plain; version=0.0.4; charset=utf-8"
	intelRefreshInterval = 24 * time.Hour
)

type serveConfig struct {
	listenAddr       string
	metricsAddr      string
	window           time.Duration
	maxSeries        int
	providerFallback string
	recOpts          recommend.Options
	intelOpts        intel.Options
}

func runServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)

	listenAddr := fs.String("listen", "0.0.0.0:4318", "OTLP/HTTP trace receiver address")
	metricsAddr := fs.String("metrics-listen", "0.0.0.0:9090", "Prometheus /metrics and /healthz address")
	window := fs.Duration("window", metrics.DefaultWindow, "rolling recommendation window (e.g. 24h)")
	maxSeries := fs.Int("max-series", metrics.DefaultMaxSeries, "maximum distinct metric series before folding into other")
	excludeRaw := fs.String("exclude-providers", "", "comma-separated providers excluded from switch suggestions")
	ignoreRaw := fs.String("ignore", "", "comma-separated rule codes or IDs to suppress")
	providerFallback := fs.String("provider-fallback", "", "provider for GenAI usage missing one")
	intelFile := fs.String("intel", "", "path to a local model intelligence pack JSON file")
	offline := fs.Bool("offline", false, "disable network requests; use local cache or embedded snapshot")
	refreshIntel := fs.Bool("refresh-intel", false, "bypass cache TTL and refresh model intelligence pack on startup")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "ashline serve: expected flags only")
		return 2
	}
	if *window < time.Hour {
		fmt.Fprintln(stderr, "ashline serve: --window must be at least 1h")
		return 2
	}
	if *maxSeries <= 0 {
		fmt.Fprintln(stderr, "ashline serve: --max-series must be > 0")
		return 2
	}

	excludedProviders, err := parseProviderList(*excludeRaw)
	if err != nil {
		fmt.Fprintf(stderr, "ashline serve: %v\n", err)
		return 2
	}
	ignoredRules, err := parseIgnoreRules(*ignoreRaw)
	if err != nil {
		fmt.Fprintf(stderr, "ashline serve: %v\n", err)
		return 2
	}
	fb := strings.ToLower(strings.TrimSpace(*providerFallback))
	if fb != "" && !event.ValidProviderID(fb) {
		fmt.Fprintln(stderr, "ashline serve: --provider-fallback requires one provider ID")
		return 2
	}

	cfg := serveConfig{
		listenAddr:       *listenAddr,
		metricsAddr:      *metricsAddr,
		window:           *window,
		maxSeries:        *maxSeries,
		providerFallback: fb,
		recOpts:          recommend.Options{ExcludeProviders: excludedProviders, IgnoreRules: ignoredRules},
		intelOpts:        intel.Options{FilePath: *intelFile, Offline: *offline, Refresh: *refreshIntel},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, cfg, stderr, nil); err != nil {
		fmt.Fprintf(stderr, "ashline serve: %v\n", err)
		return 1
	}
	return 0
}

type serveAddrs struct {
	otlp    string
	metrics string
}

func serve(ctx context.Context, cfg serveConfig, stderr io.Writer, ready chan<- serveAddrs) error {
	intelRes, err := intel.Load(cfg.intelOpts)
	if err != nil {
		return err
	}
	store := metrics.NewStore(intelRes.Pack, metrics.Config{
		Window:           cfg.window,
		MaxSeries:        cfg.maxSeries,
		RecommendOptions: cfg.recOpts,
	})

	otlpListener, err := net.Listen("tcp", cfg.listenAddr)
	if err != nil {
		return fmt.Errorf("listen OTLP (%s): %w", cfg.listenAddr, err)
	}
	defer otlpListener.Close()

	metricsListener, err := net.Listen("tcp", cfg.metricsAddr)
	if err != nil {
		return fmt.Errorf("listen metrics (%s): %w", cfg.metricsAddr, err)
	}
	defer metricsListener.Close()

	otlpMux := http.NewServeMux()
	otlpMux.HandleFunc("/healthz", handleHealthz)
	otlpMux.Handle(capturePath, newServeTraceHandler(store, cfg.providerFallback))

	metricsMux := http.NewServeMux()
	metricsMux.HandleFunc("/healthz", handleHealthz)
	metricsMux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", prometheusMediaType)
		if err := store.WritePrometheus(w); err != nil {
			http.Error(w, "failed to render metrics", http.StatusInternalServerError)
		}
	})

	otlpServer := newQuietHTTPServer(otlpMux)
	metricsServer := newQuietHTTPServer(metricsMux)

	errCh := make(chan error, 2)
	go func() { errCh <- otlpServer.Serve(otlpListener) }()
	go func() { errCh <- metricsServer.Serve(metricsListener) }()

	if !cfg.intelOpts.Offline && strings.TrimSpace(cfg.intelOpts.FilePath) == "" {
		go refreshIntelLoop(ctx, store, cfg.intelOpts, stderr)
	}

	if ready != nil {
		ready <- serveAddrs{otlp: otlpListener.Addr().String(), metrics: metricsListener.Addr().String()}
	}
	fmt.Fprintf(stderr, "ashline serve: OTLP receiver at http://%s%s\n", otlpListener.Addr().String(), capturePath)
	fmt.Fprintf(stderr, "ashline serve: metrics at http://%s/metrics (window=%s, max-series=%d, intel=%s)\n",
		metricsListener.Addr().String(), cfg.window, cfg.maxSeries, intelRes.Pack.PackVersion)

	var serveErr error
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = otlpServer.Shutdown(shutdownCtx)
	_ = metricsServer.Shutdown(shutdownCtx)
	return serveErr
}

func newQuietHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		// Never log request payloads or headers.
		ErrorLog: log.New(io.Discard, "", 0),
	}
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func newServeTraceHandler(store *metrics.Store, providerFallback string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		mediaType, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil {
			http.Error(w, "Content-Type required", http.StatusUnsupportedMediaType)
			return
		}
		body, code := readCaptureBody(w, req)
		if code != 0 {
			if mediaType == protobufMediaType {
				writeCaptureError(w, code, http.StatusText(code))
			} else {
				http.Error(w, http.StatusText(code), code)
			}
			return
		}

		// Use a fresh per-batch Scanner so zero span attribution state
		// accumulates across requests.
		scanner := event.NewScanner(providerFallback, store.Record)
		switch mediaType {
		case protobufMediaType:
			var batch tracepb.ExportTraceServiceRequest
			if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &batch); err != nil {
				writeCaptureError(w, http.StatusBadRequest, "invalid OTLP trace request")
				return
			}
			scanner.ScanResourceSpans(batch.GetResourceSpans())
			scanner.Finish()
			w.Header().Set("Content-Type", protobufMediaType)
			w.WriteHeader(http.StatusOK)
		case jsonMediaType:
			if err := scanner.Scan(bytes.NewReader(body)); err != nil {
				http.Error(w, "invalid OTLP JSON trace request", http.StatusBadRequest)
				return
			}
			scanner.Finish()
			w.Header().Set("Content-Type", jsonMediaType)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
		default:
			http.Error(w, "OTLP/HTTP Protobuf or JSON required", http.StatusUnsupportedMediaType)
		}
	})
}

func refreshIntelLoop(ctx context.Context, store *metrics.Store, opts intel.Options, stderr io.Writer) {
	ticker := time.NewTicker(intelRefreshInterval)
	defer ticker.Stop()
	refreshOpts := opts
	refreshOpts.Refresh = true
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			res, err := intel.Load(refreshOpts)
			if err != nil {
				fmt.Fprintf(stderr, "ashline serve: intel refresh failed: %v\n", err)
				continue
			}
			if res.Pack != nil {
				store.SetPack(res.Pack)
				fmt.Fprintf(stderr, "ashline serve: refreshed intel pack %s\n", res.Pack.PackVersion)
			}
		}
	}
}
