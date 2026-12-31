package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func runCapture(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("capture", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var flags reportFlags
	flags.register(fs)
	port := fs.Int("port", 4318, "local OTLP/HTTP port on 127.0.0.1")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *port < 1 || *port > 65535 {
		fmt.Fprintln(stderr, "ashline capture: expected flags only and a --port between 1 and 65535")
		return 2
	}
	settings, err := flags.resolve(fs)
	if err != nil {
		fmt.Fprintf(stderr, "ashline capture: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := capture(ctx, *port, settings, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "ashline capture: %v\n", err)
		return 1
	}
	return 0
}

func capture(ctx context.Context, port int, settings reportSettings, stdout, stderr io.Writer) error {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("cannot listen for OTLP/HTTP traces (use --port to select another local port): %w", err)
	}
	defer listener.Close()

	intelRes, err := settings.loadIntel(stderr)
	if err != nil {
		return err
	}
	endpoint := "http://" + listener.Addr().String() + capturePath
	report := settings.newReport(endpoint, intelRes)
	receiver := newCaptureReceiver(endpoint, settings.providerFallback, report.add)
	server := &http.Server{
		Handler:           receiver,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      8 * time.Second,
		IdleTimeout:       15 * time.Second,
		// All request diagnostics use fixed messages and never log payloads.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	fmt.Fprintf(stderr, "ashline capture: waiting for OTLP/HTTP Protobuf traces at %s\n", endpoint)
	fmt.Fprintln(stderr, "ashline capture: finish your workload, then press Ctrl+C for the report")
	receiveErr := waitForCapture(ctx, server, served, receiver, stderr)
	summary, received, inference := receiver.finish()
	reportCaptureDiagnostics(stderr, summary, received, inference)
	if receiver.fallbackCalls > 0 {
		fmt.Fprintf(stderr, "ashline capture: provider fallback %s used for %d %s\n",
			receiver.fallbackProvider, receiver.fallbackCalls, countNoun(receiver.fallbackCalls, "call", "calls"))
	}
	return errors.Join(receiveErr, report.write(stdout, summary))
}

func waitForCapture(ctx context.Context, server *http.Server, served <-chan error, receiver *captureReceiver, stderr io.Writer) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var previous captureProgress
	terminal := isCaptureTerminal(stderr)
	inline := terminal && !strings.EqualFold(os.Getenv("TERM"), "dumb")
	defer func() {
		if terminal {
			fmt.Fprintln(stderr)
		}
		writeCaptureProgress(stderr, previous, receiver.progress(), false)
	}()
	for {
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			if err := server.Shutdown(shutdown); err != nil {
				_ = server.Close()
				return err
			}
			return nil
		case err := <-served:
			_ = server.Close()
			return err
		case <-ticker.C:
			progress := receiver.progress()
			writeCaptureProgress(stderr, previous, progress, inline)
			previous = progress
		}
	}
}

func isCaptureTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func writeCaptureProgress(w io.Writer, previous, current captureProgress, inline bool) {
	if current.received && !previous.received {
		fmt.Fprintln(w, "ashline capture: receiving traces")
	}
	if current.usageSpans == previous.usageSpans {
		return
	}

	line := fmt.Sprintf("ashline capture: received %d %s with token usage",
		current.usageSpans, countNoun(current.usageSpans, "span", "spans"))
	if inline {
		fmt.Fprintf(w, "\r%s", line)
		return
	}
	fmt.Fprintln(w, line)
}

func countNoun(count int, singular, plural string) string {
	if count == 1 {
		return singular
	}
	return plural
}

func reportCaptureDiagnostics(w io.Writer, summary streamSummary, received, inference int) {
	switch {
	case received == 0:
		fmt.Fprintln(w, "ashline capture: received no trace spans; check the exporter endpoint and protocol")
	case inference == 0:
		fmt.Fprintln(w, "ashline capture: received trace spans, but found no GenAI inference spans")
	case summary.MatchedSpans == 0:
		fmt.Fprintln(w, "ashline capture: found GenAI inference spans, but none had usable token counts and attribution")
	}
	if summary.MissingUsageSpans > 0 {
		fmt.Fprintf(w, "ashline capture: skipped %d GenAI inference spans missing input or output token counts\n", summary.MissingUsageSpans)
	}
	if summary.MissingModelSpans > 0 {
		fmt.Fprintf(w, "ashline capture: %d GenAI usage spans are missing a model; include related parent spans\n", summary.MissingModelSpans)
	}
	if summary.MissingProviderSpans > 0 {
		fmt.Fprintf(w, "ashline capture: %d GenAI usage spans are missing a provider; set provider_fallback in ashline.toml or pass --provider-fallback\n", summary.MissingProviderSpans)
	}
}
