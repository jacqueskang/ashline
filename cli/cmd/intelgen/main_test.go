package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func fixedNow() time.Time {
	return time.Date(2026, 12, 24, 3, 17, 0, 0, time.UTC)
}

func writeJSONFile(t *testing.T, dir, name string, v any) string {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func sampleCurated() curatedFile {
	disc := 50.0
	cr := 0.3
	cw := 3.75
	in := 3.0
	out := 15.0
	return curatedFile{
		SchemaVersion: "1",
		Models: map[string]curatedModel{
			"gpt-4o": {
				Provider:                "openai",
				Tier:                    "flagship",
				Upstream:                &curatedUpstream{ModelsDev: "openai/gpt-4o", LiteLLM: "gpt-4o"},
				SupportsPromptCaching:   true,
				SupportsBatch:           true,
				DefaultBatchDiscountPct: &disc,
				LosslessReplacement:     "gpt-4.1",
			},
			"gpt-4.1": {
				Provider:                "openai",
				Tier:                    "flagship",
				Upstream:                &curatedUpstream{LiteLLM: "gpt-4.1"},
				SupportsPromptCaching:   true,
				SupportsBatch:           true,
				DefaultBatchDiscountPct: &disc,
			},
			"claude-3-5-sonnet-20241022": {
				Provider: "anthropic",
				Tier:     "mid",
				StaticPrice: &priceFields{
					InputPer1M:       &in,
					OutputPer1M:      &out,
					CachedInputPer1M: &cr,
					CacheWritePer1M:  &cw,
				},
				SupportsPromptCaching:   true,
				SupportsBatch:           true,
				DefaultBatchDiscountPct: &disc,
			},
		},
	}
}

func sampleModelsDev(gpt4oIn, gpt4oOut, gpt4oCache float64) map[string]any {
	return map[string]any{
		"openai": map[string]any{
			"models": map[string]any{
				"gpt-4o": map[string]any{
					"cost": map[string]any{
						"input":      gpt4oIn,
						"output":     gpt4oOut,
						"cache_read": gpt4oCache,
					},
				},
			},
		},
	}
}

func sampleLiteLLM(gpt4oIn, gpt4oOut, gpt41In, gpt41Out float64) map[string]any {
	return map[string]any{
		"sample_spec": map[string]any{
			"mode": "chat",
		},
		"gpt-4o": map[string]any{
			"input_cost_per_token":         gpt4oIn / 1_000_000,
			"output_cost_per_token":        gpt4oOut / 1_000_000,
			"cache_read_input_token_cost":  1.25 / 1_000_000,
			"input_cost_per_token_batches": (gpt4oIn * 0.5) / 1_000_000,
		},
		"gpt-4.1": map[string]any{
			"input_cost_per_token":         gpt41In / 1_000_000,
			"output_cost_per_token":        gpt41Out / 1_000_000,
			"cache_read_input_token_cost":  0.5 / 1_000_000,
			"input_cost_per_token_batches": (gpt41In * 0.5) / 1_000_000,
		},
	}
}

func newJSONServer(t *testing.T, routes map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if raw, isBytes := payload.([]byte); isBytes {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestIntelGen_HappyPathAndStaticModel(t *testing.T) {
	dir := t.TempDir()
	curatedPath := writeJSONFile(t, dir, "curated.json", sampleCurated())
	outPath := filepath.Join(dir, "models.json")
	reportPath := filepath.Join(dir, "report.md")

	srv := newJSONServer(t, map[string]any{
		"/mdev.json":    sampleModelsDev(2.5, 10.0, 1.25),
		"/litellm.json": sampleLiteLLM(2.5, 10.0, 2.0, 8.0),
	})

	var stdout, stderr bytes.Buffer
	rc := run([]string{
		"--curated", curatedPath,
		"--models-dev-url", srv.URL + "/mdev.json",
		"--litellm-url", srv.URL + "/litellm.json",
		"--live-url", srv.URL + "/missing.json", // 404 falls back to embedded
		"--out", outPath,
		"--report-out", reportPath,
	}, &stdout, &stderr, fixedNow, srv.Client())

	if rc != exitCodeOK {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", rc, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "STATUS=changed" {
		t.Fatalf("expected STATUS=changed, got %q", stdout.String())
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	pack, err := intel.Parse(raw)
	if err != nil {
		t.Fatalf("intel.Parse failed: %v", err)
	}
	if pack.PackVersion != "2026-12-24" {
		t.Fatalf("expected pack_version 2026-12-24, got %q", pack.PackVersion)
	}
	if len(pack.Models) != 3 {
		t.Fatalf("expected 3 models, got %d", len(pack.Models))
	}
	retired, ok := pack.Models["claude-3-5-sonnet-20241022"]
	if !ok || retired.InputPer1M != 3.0 || retired.OutputPer1M != 15.0 {
		t.Fatalf("unexpected retired static model: %+v (ok=%v)", retired, ok)
	}
	gpt4o := pack.Models["gpt-4o"]
	if !gpt4o.SupportsBatch || gpt4o.BatchDiscountPct == nil || *gpt4o.BatchDiscountPct != 50 {
		t.Fatalf("expected batch discount 50%% on gpt-4o, got %+v", gpt4o)
	}

	// Second run using local file:// URL for models.dev and serving previous output as live -> unchanged byte-for-byte.
	mdevFile := writeJSONFile(t, dir, "mdev-local.json", sampleModelsDev(2.5, 10.0, 1.25))
	srv2 := newJSONServer(t, map[string]any{
		"/litellm.json": sampleLiteLLM(2.5, 10.0, 2.0, 8.0),
		"/live.json":    raw,
	})
	laterNow := func() time.Time { return fixedNow().Add(24 * time.Hour) }
	outPath2 := filepath.Join(dir, "models-2.json")
	reportPath2 := filepath.Join(dir, "report-2.md")
	stdout.Reset()
	stderr.Reset()
	rc = run([]string{
		"--curated", curatedPath,
		"--models-dev-url", "file://" + mdevFile,
		"--litellm-url", srv2.URL + "/litellm.json",
		"--live-url", srv2.URL + "/live.json",
		"--out", outPath2,
		"--report-out", reportPath2,
	}, &stdout, &stderr, laterNow, srv2.Client())
	if rc != exitCodeOK {
		t.Fatalf("unchanged run expected exit 0, got %d (stderr=%s)", rc, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "STATUS=unchanged" {
		t.Fatalf("expected STATUS=unchanged, got %q", stdout.String())
	}
	raw2, err := os.ReadFile(outPath2)
	if err != nil {
		t.Fatalf("read out2: %v", err)
	}
	if !bytes.Equal(raw, raw2) {
		t.Fatalf("expected unchanged output to preserve live bytes identically")
	}
}

func TestIntelGen_DualSourceDiffBlocked(t *testing.T) {
	dir := t.TempDir()
	curatedPath := writeJSONFile(t, dir, "curated.json", sampleCurated())
	outPath := filepath.Join(dir, "models.json")
	reportPath := filepath.Join(dir, "report.md")

	// gpt-4o input differs by ~9.1% (> 5% threshold).
	srv := newJSONServer(t, map[string]any{
		"/mdev.json":    sampleModelsDev(2.5, 10.0, 1.25),
		"/litellm.json": sampleLiteLLM(2.75, 10.0, 2.0, 8.0),
	})

	var stdout, stderr bytes.Buffer
	rc := run([]string{
		"--curated", curatedPath,
		"--models-dev-url", srv.URL + "/mdev.json",
		"--litellm-url", srv.URL + "/litellm.json",
		"--live-url", srv.URL + "/missing.json",
		"--out", outPath,
		"--report-out", reportPath,
	}, &stdout, &stderr, fixedNow, srv.Client())

	if rc != exitCodeCircuitBreaker {
		t.Fatalf("expected exit 2, got %d (stdout=%q stderr=%q)", rc, stdout.String(), stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "STATUS=blocked" {
		t.Fatalf("expected STATUS=blocked, got %q", stdout.String())
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("expected blocked run not to write %s", outPath)
	}
	report, err := os.ReadFile(reportPath)
	if err != nil || !strings.Contains(string(report), "dual-source input_per_1m mismatch") {
		t.Fatalf("expected mismatch in report, got: %s (err=%v)", report, err)
	}
}

func TestIntelGen_PriceJumpBlockedAndOverrideAllows(t *testing.T) {
	dir := t.TempDir()
	curated := sampleCurated()
	curatedPath := writeJSONFile(t, dir, "curated.json", curated)
	outPath := filepath.Join(dir, "models.json")
	reportPath := filepath.Join(dir, "report.md")

	// gpt-4o input jumped from $2.50 (embedded baseline) to $5.00 (+100% > 50%), both sources agree.
	srv := newJSONServer(t, map[string]any{
		"/mdev.json":    sampleModelsDev(5.0, 10.0, 1.25),
		"/litellm.json": sampleLiteLLM(5.0, 10.0, 2.0, 8.0),
	})

	var stdout, stderr bytes.Buffer
	rc := run([]string{
		"--curated", curatedPath,
		"--models-dev-url", srv.URL + "/mdev.json",
		"--litellm-url", srv.URL + "/litellm.json",
		"--live-url", srv.URL + "/missing.json",
		"--out", outPath,
		"--report-out", reportPath,
	}, &stdout, &stderr, fixedNow, srv.Client())

	if rc != exitCodeCircuitBreaker {
		t.Fatalf("expected exit 2 on price jump, got %d", rc)
	}
	report, _ := os.ReadFile(reportPath)
	if !strings.Contains(string(report), "jumped 100.00%") {
		t.Fatalf("expected jump anomaly in report, got: %s", report)
	}

	// Adding explicit manual override lets it pass.
	in := 5.0
	out := 10.0
	m := curated.Models["gpt-4o"]
	m.Overrides = &modelOverrides{InputPer1M: &in, OutputPer1M: &out}
	curated.Models["gpt-4o"] = m
	overridePath := writeJSONFile(t, dir, "curated-override.json", curated)

	stdout.Reset()
	stderr.Reset()
	rc = run([]string{
		"--curated", overridePath,
		"--models-dev-url", srv.URL + "/mdev.json",
		"--litellm-url", srv.URL + "/litellm.json",
		"--live-url", srv.URL + "/missing.json",
		"--out", outPath,
		"--report-out", reportPath,
	}, &stdout, &stderr, fixedNow, srv.Client())

	if rc != exitCodeOK {
		t.Fatalf("expected exit 0 with override, got %d (stderr=%s)", rc, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "STATUS=changed" {
		t.Fatalf("expected STATUS=changed, got %q", stdout.String())
	}
}

func TestIntelGen_SanityAndMissingUpstreamBlocked(t *testing.T) {
	cases := []struct {
		name    string
		mdev    map[string]any
		litellm map[string]any
		wantSub string
	}{
		{
			name:    "missing upstream model",
			mdev:    map[string]any{"openai": map[string]any{"models": map[string]any{}}},
			litellm: sampleLiteLLM(2.5, 10.0, 2.0, 8.0),
			wantSub: "models.dev lookup failed",
		},
		{
			name:    "zero price",
			mdev:    sampleModelsDev(0, 10.0, 0),
			litellm: sampleLiteLLM(0, 10.0, 2.0, 8.0),
			wantSub: "input_per_1m must be > 0",
		},
		{
			name:    "cached exceeds input",
			mdev:    sampleModelsDev(2.5, 10.0, 3.0),
			litellm: sampleLiteLLM(2.5, 10.0, 2.0, 8.0),
			wantSub: "exceeds input_per_1m",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			curatedPath := writeJSONFile(t, dir, "curated.json", sampleCurated())
			outPath := filepath.Join(dir, "models.json")
			reportPath := filepath.Join(dir, "report.md")
			srv := newJSONServer(t, map[string]any{
				"/mdev.json":    tc.mdev,
				"/litellm.json": tc.litellm,
			})

			var stdout, stderr bytes.Buffer
			rc := run([]string{
				"--curated", curatedPath,
				"--models-dev-url", srv.URL + "/mdev.json",
				"--litellm-url", srv.URL + "/litellm.json",
				"--live-url", srv.URL + "/missing.json",
				"--out", outPath,
				"--report-out", reportPath,
			}, &stdout, &stderr, fixedNow, srv.Client())

			if rc != exitCodeCircuitBreaker {
				t.Fatalf("expected exit 2, got %d (stderr=%s)", rc, stderr.String())
			}
			if _, err := os.Stat(outPath); !os.IsNotExist(err) {
				t.Fatalf("expected blocked run not to write %s", outPath)
			}
			report, _ := os.ReadFile(reportPath)
			if !strings.Contains(string(report), tc.wantSub) {
				t.Fatalf("expected %q in report, got: %s", tc.wantSub, report)
			}
		})
	}
}
