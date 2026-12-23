package main

import (
	"bytes"
	"encoding/json"
	"fmt"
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

func TestIntelGen_AutoIngestAndPrecedence(t *testing.T) {
	dir := t.TempDir()
	curated := sampleCurated()
	curated.AutoProviders = []string{"openai", "deepseek", "google", "mistral"}
	curatedPath := writeJSONFile(t, dir, "curated.json", curated)
	outPath := filepath.Join(dir, "models.json")
	reportPath := filepath.Join(dir, "report.md")

	mdev := map[string]any{
		"openai": map[string]any{
			"models": map[string]any{
				"gpt-4o": map[string]any{
					"cost":       map[string]any{"input": 2.5, "output": 10.0, "cache_read": 1.25},
					"modalities": map[string]any{"output": []string{"text"}},
				},
				"o3": map[string]any{
					"cost":       map[string]any{"input": 2.0, "output": 8.0, "cache_read": 0.5},
					"modalities": map[string]any{"output": []string{"text"}},
				},
				"gpt-4o-realtime-preview": map[string]any{
					"cost":       map[string]any{"input": 5.0, "output": 20.0},
					"modalities": map[string]any{"output": []string{"text", "audio"}},
				},
				"gpt-free": map[string]any{
					"cost":       map[string]any{"input": 0.0, "output": 0.0},
					"modalities": map[string]any{"output": []string{"text"}},
				},
				"gpt-bad-cache": map[string]any{
					"cost":       map[string]any{"input": 1.0, "output": 2.0, "cache_read": 1.5},
					"modalities": map[string]any{"output": []string{"text"}},
				},
			},
		},
		"deepseek": map[string]any{
			"models": map[string]any{
				"deepseek-chat": map[string]any{
					"cost":       map[string]any{"input": 0.28, "output": 0.42, "cache_read": 0.028},
					"modalities": map[string]any{"output": []string{"text"}},
				},
				"deepseek-reasoner": map[string]any{
					"cost":       map[string]any{"input": 0.55, "output": 2.19},
					"modalities": map[string]any{"output": []string{"text"}},
				},
			},
		},
		"google": map[string]any{
			"models": map[string]any{
				"gemini-2.5-pro": map[string]any{
					"cost":       map[string]any{"input": 1.25, "output": 10.0, "cache_read": 0.125},
					"modalities": map[string]any{"output": []string{"text"}},
				},
				"gemini-2.5-flash-image": map[string]any{
					"cost":       map[string]any{"input": 0.3, "output": 2.5},
					"modalities": map[string]any{"output": []string{"text", "image"}},
				},
				"imagen-3": map[string]any{
					"cost":       map[string]any{"input": 0.5, "output": 1.0},
					"modalities": map[string]any{"output": []string{"image"}},
				},
			},
		},
		"mistral": map[string]any{
			"models": map[string]any{
				"deepseek-chat": map[string]any{
					"cost":       map[string]any{"input": 9.99, "output": 9.99},
					"modalities": map[string]any{"output": []string{"text"}},
				},
				"mistral-large-latest": map[string]any{
					"cost":       map[string]any{"input": 2.0, "output": 20.0},
					"modalities": map[string]any{"output": []string{"text"}},
				},
			},
		},
	}

	litellm := sampleLiteLLM(2.5, 10.0, 2.0, 8.0)
	litellm["gemini/gemini-2.5-pro"] = map[string]any{
		"input_cost_per_token":         1.25 / 1_000_000,
		"output_cost_per_token":        10.0 / 1_000_000,
		"input_cost_per_token_batches": (1.25 * 0.5) / 1_000_000,
	}

	srv := newJSONServer(t, map[string]any{
		"/mdev.json":    mdev,
		"/litellm.json": litellm,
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

	// Curated gpt-4o preserves lossless_replacement.
	if got := pack.Models["gpt-4o"]; got.LosslessReplacement != "gpt-4.1" {
		t.Fatalf("expected curated gpt-4o lossless_replacement=gpt-4.1, got %+v", got)
	}

	// Cross-provider duplicate owned by deepseek (earlier than mistral).
	ds, ok := pack.Models["deepseek-chat"]
	if !ok || ds.Provider != "deepseek" || ds.InputPer1M != 0.28 || ds.Tier != "nano" || !ds.SupportsPromptCaching {
		t.Fatalf("unexpected deepseek-chat spec: %+v (ok=%v)", ds, ok)
	}

	// Heuristic tiers and zero auto-generated recommendations.
	for id, wantTier := range map[string]string{
		"o3":                   "reasoning",
		"deepseek-reasoner":    "reasoning",
		"deepseek-chat":        "nano",
		"gemini-2.5-pro":       "mid",
		"mistral-large-latest": "flagship",
	} {
		spec, exists := pack.Models[id]
		if !exists {
			t.Fatalf("expected auto model %q to be present", id)
		}
		if spec.Tier != wantTier {
			t.Fatalf("model %q: expected tier %q, got %q", id, wantTier, spec.Tier)
		}
		if spec.LosslessReplacement != "" || len(spec.DowngradeCandidates) > 0 {
			t.Fatalf("auto model %q must not have recommendations: %+v", id, spec)
		}
	}

	// LiteLLM batch enrichment via gemini/<id>.
	gp := pack.Models["gemini-2.5-pro"]
	if !gp.SupportsBatch || gp.BatchDiscountPct == nil || *gp.BatchDiscountPct != 50 {
		t.Fatalf("expected batch discount 50%% on gemini-2.5-pro, got %+v", gp)
	}

	// Filtered / malformed entries must be absent.
	for _, excluded := range []string{"gpt-4o-realtime-preview", "gpt-free", "gpt-bad-cache", "gemini-2.5-flash-image", "imagen-3"} {
		if _, exists := pack.Models[excluded]; exists {
			t.Fatalf("expected model %q to be excluded", excluded)
		}
	}

	report, _ := os.ReadFile(reportPath)
	if !strings.Contains(string(report), "gpt-bad-cache") || !strings.Contains(string(report), "auto-ingested") {
		t.Fatalf("expected skipped malformed entry and auto-ingested count in report, got: %s", report)
	}
}

func TestIntelGen_ModelCountDropBlocked(t *testing.T) {
	dir := t.TempDir()
	curated := sampleCurated()
	curated.AutoProviders = []string{"deepseek"}
	curatedPath := writeJSONFile(t, dir, "curated.json", curated)
	outPath := filepath.Join(dir, "models.json")
	reportPath := filepath.Join(dir, "report.md")

	// Live baseline has 25 models (3 curated + 22 auto).
	baseModels := map[string]outputModelSpec{
		"gpt-4o":                     {Provider: "openai", Tier: "flagship", InputPer1M: 2.5, OutputPer1M: 10.0},
		"gpt-4.1":                    {Provider: "openai", Tier: "flagship", InputPer1M: 2.0, OutputPer1M: 8.0},
		"claude-3-5-sonnet-20241022": {Provider: "anthropic", Tier: "mid", InputPer1M: 3.0, OutputPer1M: 15.0},
	}
	dsModels := map[string]any{}
	for i := range 22 {
		id := fmt.Sprintf("ds-model-%02d", i)
		baseModels[id] = outputModelSpec{Provider: "deepseek", Tier: "mini", InputPer1M: 0.5, OutputPer1M: 1.0}
		if i < 12 { // Keep only 12 -> total 15 (40% drop > 30% threshold).
			dsModels[id] = map[string]any{
				"cost":       map[string]any{"input": 0.5, "output": 1.0},
				"modalities": map[string]any{"output": []string{"text"}},
			}
		}
	}
	baselinePack := outputPack{
		SchemaVersion: "1",
		PackVersion:   "2026-12-23",
		GeneratedAt:   "2026-12-23T03:17:00Z",
		Currency:      "USD",
		Models:        baseModels,
	}
	liveBytes, err := marshalPack(baselinePack)
	if err != nil {
		t.Fatalf("marshal baseline: %v", err)
	}

	srv := newJSONServer(t, map[string]any{
		"/mdev.json": map[string]any{
			"openai": map[string]any{
				"models": map[string]any{
					"gpt-4o": map[string]any{"cost": map[string]any{"input": 2.5, "output": 10.0, "cache_read": 1.25}},
				},
			},
			"deepseek": map[string]any{"models": dsModels},
		},
		"/litellm.json": sampleLiteLLM(2.5, 10.0, 2.0, 8.0),
		"/live.json":    liveBytes,
	})

	var stdout, stderr bytes.Buffer
	rc := run([]string{
		"--curated", curatedPath,
		"--models-dev-url", srv.URL + "/mdev.json",
		"--litellm-url", srv.URL + "/litellm.json",
		"--live-url", srv.URL + "/live.json",
		"--out", outPath,
		"--report-out", reportPath,
	}, &stdout, &stderr, fixedNow, srv.Client())

	if rc != exitCodeCircuitBreaker {
		t.Fatalf("expected exit 2 on model count drop, got %d (stdout=%q stderr=%s)", rc, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("expected blocked run not to write %s", outPath)
	}
	report, _ := os.ReadFile(reportPath)
	if !strings.Contains(string(report), "total model count dropped 40.00%") {
		t.Fatalf("expected model count drop anomaly in report, got: %s", report)
	}
}

func TestIntelGen_AutoModelPriceJumpBlocked(t *testing.T) {
	dir := t.TempDir()
	curated := sampleCurated()
	curated.AutoProviders = []string{"deepseek"}
	curatedPath := writeJSONFile(t, dir, "curated.json", curated)
	outPath := filepath.Join(dir, "models.json")
	reportPath := filepath.Join(dir, "report.md")

	baselinePack := outputPack{
		SchemaVersion: "1",
		PackVersion:   "2026-12-23",
		GeneratedAt:   "2026-12-23T03:17:00Z",
		Currency:      "USD",
		Models: map[string]outputModelSpec{
			"gpt-4o":                     {Provider: "openai", Tier: "flagship", InputPer1M: 2.5, OutputPer1M: 10.0},
			"gpt-4.1":                    {Provider: "openai", Tier: "flagship", InputPer1M: 2.0, OutputPer1M: 8.0},
			"claude-3-5-sonnet-20241022": {Provider: "anthropic", Tier: "mid", InputPer1M: 3.0, OutputPer1M: 15.0},
			"deepseek-chat":              {Provider: "deepseek", Tier: "nano", InputPer1M: 0.28, OutputPer1M: 0.42},
		},
	}
	liveBytes, err := marshalPack(baselinePack)
	if err != nil {
		t.Fatalf("marshal baseline: %v", err)
	}

	// deepseek-chat input jumps from $0.28 to $0.60 (+114.29% > 50%).
	srv := newJSONServer(t, map[string]any{
		"/mdev.json": map[string]any{
			"openai": map[string]any{
				"models": map[string]any{
					"gpt-4o": map[string]any{"cost": map[string]any{"input": 2.5, "output": 10.0, "cache_read": 1.25}},
				},
			},
			"deepseek": map[string]any{
				"models": map[string]any{
					"deepseek-chat": map[string]any{
						"cost":       map[string]any{"input": 0.60, "output": 0.42},
						"modalities": map[string]any{"output": []string{"text"}},
					},
				},
			},
		},
		"/litellm.json": sampleLiteLLM(2.5, 10.0, 2.0, 8.0),
		"/live.json":    liveBytes,
	})

	var stdout, stderr bytes.Buffer
	rc := run([]string{
		"--curated", curatedPath,
		"--models-dev-url", srv.URL + "/mdev.json",
		"--litellm-url", srv.URL + "/litellm.json",
		"--live-url", srv.URL + "/live.json",
		"--out", outPath,
		"--report-out", reportPath,
	}, &stdout, &stderr, fixedNow, srv.Client())

	if rc != exitCodeCircuitBreaker {
		t.Fatalf("expected exit 2 on auto model price jump, got %d (stdout=%q stderr=%s)", rc, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("expected blocked run not to write %s", outPath)
	}
	report, _ := os.ReadFile(reportPath)
	if !strings.Contains(string(report), "`deepseek-chat`: input_per_1m jumped") {
		t.Fatalf("expected deepseek-chat jump anomaly in report, got: %s", report)
	}
}
