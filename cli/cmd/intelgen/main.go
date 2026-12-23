// Command intelgen generates a validated Ashline model intelligence pack from
// a curated whitelist and dual upstream pricing sources (models.dev + LiteLLM),
// enforcing cross-source verification, sanity checks, and price-jump circuit
// breakers.
//
// Exit codes:
//
//	0 — Pack generated (STATUS=changed or STATUS=unchanged on stdout)
//	1 — Operational / I/O / configuration error
//	2 — Circuit breaker triggered (STATUS=blocked on stdout)
package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

const (
	defaultCuratedPath      = "intel/curated.v1.json"
	defaultModelsDevURL     = "https://models.dev/api.json"
	defaultLiteLLMURL       = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	defaultLiveURL          = intel.DefaultURL
	defaultMaxJumpPct       = 50.0
	defaultMaxSourceDiff    = 5.0
	defaultMaxDropPct       = 30.0
	minBaselineForDropGuard = 20
	defaultHTTPTimeout      = 30 * time.Second
	maxUpstreamBytes        = 64 << 20 // 64 MiB safety cap
	userAgent               = "ashline-intelgen/1"
	exitCodeOK              = 0
	exitCodeError           = 1
	exitCodeCircuitBreaker  = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, time.Now, nil))
}

func run(args []string, stdout, stderr io.Writer, nowFn func() time.Time, client *http.Client) int {
	fs := flag.NewFlagSet("intelgen", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cfg config
	fs.StringVar(&cfg.curatedPath, "curated", defaultCuratedPath, "path to curated model whitelist JSON")
	fs.StringVar(&cfg.modelsDevURL, "models-dev-url", defaultModelsDevURL, "models.dev API URL or local file path")
	fs.StringVar(&cfg.liteLLMURL, "litellm-url", defaultLiteLLMURL, "LiteLLM pricing JSON URL or local file path")
	fs.StringVar(&cfg.liveURL, "live-url", defaultLiveURL, "live published intel pack URL (falls back to embedded baseline)")
	fs.StringVar(&cfg.outPath, "out", "", "output JSON path")
	fs.StringVar(&cfg.reportOutPath, "report-out", "", "optional Markdown diff/anomaly report output path")
	fs.Float64Var(&cfg.maxJumpPct, "max-jump-pct", defaultMaxJumpPct, "maximum allowed price jump percentage vs baseline")
	fs.Float64Var(&cfg.maxSourceDiff, "max-source-diff-pct", defaultMaxSourceDiff, "maximum allowed relative difference between dual sources")
	fs.Float64Var(&cfg.maxDropPct, "max-drop-pct", defaultMaxDropPct, "maximum allowed total model count drop percentage vs baseline")

	if err := fs.Parse(args); err != nil {
		return exitCodeError
	}
	if cfg.outPath == "" {
		fmt.Fprintln(stderr, "intelgen: --out is required")
		return exitCodeError
	}
	if cfg.maxJumpPct < 0 || cfg.maxSourceDiff < 0 || cfg.maxDropPct < 0 {
		fmt.Fprintln(stderr, "intelgen: thresholds must be non-negative")
		return exitCodeError
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	cfg.now = nowFn
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	cfg.httpClient = client

	status, err := execute(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "intelgen: error: %v\n", err)
		return exitCodeError
	}

	fmt.Fprintf(stdout, "STATUS=%s\n", status)
	if status == "blocked" {
		return exitCodeCircuitBreaker
	}
	return exitCodeOK
}

func execute(cfg config) (string, error) {
	curated, err := loadCurated(cfg.curatedPath)
	if err != nil {
		return "", err
	}
	mdev, liteLLM, err := loadUpstreams(cfg, curated)
	if err != nil {
		return "", err
	}
	baselinePack, liveBytes, baselineLabel := loadBaseline(cfg.liveURL, cfg.httpClient)

	outModels, stats, anomalies := resolveCuratedModels(curated, mdev, liteLLM, baselinePack, cfg)
	autoAnoms := ingestAutoProviders(curated, mdev, liteLLM, baselinePack, cfg, outModels, &stats)
	anomalies = append(anomalies, autoAnoms...)
	anomalies = append(anomalies, checkModelCountDrop(baselinePack, len(outModels), cfg.maxDropPct)...)

	stats.total = len(outModels)
	stats.providerCounts = countByProvider(outModels)

	now := cfg.now().UTC()
	candidate := outputPack{
		SchemaVersion: intel.SchemaVersionV1,
		PackVersion:   now.Format("2006-01-02"),
		GeneratedAt:   now.Format(time.RFC3339),
		Currency:      intel.CurrencyUSD,
		Models:        outModels,
	}
	candidateBytes, err := marshalPack(candidate)
	if err != nil {
		return "", err
	}
	anomalies = append(anomalies, validateCandidatePack(candidateBytes)...)

	diffs := diffModels(packToOutputModels(baselinePack), outModels)
	if len(anomalies) > 0 {
		report := buildBlockedReport(now, baselineLabel, cfg, stats, anomalies)
		if err := writeReportIfRequested(cfg.reportOutPath, report); err != nil {
			return "", err
		}
		return "blocked", nil
	}

	if len(liveBytes) > 0 && reflect.DeepEqual(packToOutputModels(baselinePack), outModels) {
		if err := writeFileAtomic(cfg.outPath, liveBytes); err != nil {
			return "", err
		}
		report := buildUnchangedReport(now, baselineLabel, baselinePack.PackVersion, stats)
		if err := writeReportIfRequested(cfg.reportOutPath, report); err != nil {
			return "", err
		}
		return "unchanged", nil
	}

	if err := writeFileAtomic(cfg.outPath, candidateBytes); err != nil {
		return "", err
	}
	report := buildChangedReport(now, baselineLabel, candidate.PackVersion, stats, diffs)
	if err := writeReportIfRequested(cfg.reportOutPath, report); err != nil {
		return "", err
	}
	return "changed", nil
}
