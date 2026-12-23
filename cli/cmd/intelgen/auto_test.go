package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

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

	if got := pack.Models["gpt-4o"]; got.LosslessReplacement != "gpt-4.1" {
		t.Fatalf("expected curated gpt-4o lossless_replacement=gpt-4.1, got %+v", got)
	}

	ds, ok := pack.Models["deepseek-chat"]
	if !ok || ds.Provider != "deepseek" || ds.InputPer1M != 0.28 || ds.Tier != "nano" || !ds.SupportsPromptCaching {
		t.Fatalf("unexpected deepseek-chat spec: %+v (ok=%v)", ds, ok)
	}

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

	gp := pack.Models["gemini-2.5-pro"]
	if !gp.SupportsBatch || gp.BatchDiscountPct == nil || *gp.BatchDiscountPct != 50 {
		t.Fatalf("expected batch discount 50%% on gemini-2.5-pro, got %+v", gp)
	}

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

	baseModels := map[string]outputModelSpec{
		"gpt-4o":                     {Provider: "openai", Tier: "flagship", InputPer1M: 2.5, OutputPer1M: 10.0},
		"gpt-4.1":                    {Provider: "openai", Tier: "flagship", InputPer1M: 2.0, OutputPer1M: 8.0},
		"claude-3-5-sonnet-20241022": {Provider: "anthropic", Tier: "mid", InputPer1M: 3.0, OutputPer1M: 15.0},
	}
	dsModels := map[string]any{}
	for i := range 22 {
		id := fmt.Sprintf("ds-model-%02d", i)
		baseModels[id] = outputModelSpec{Provider: "deepseek", Tier: "mini", InputPer1M: 0.5, OutputPer1M: 1.0}
		if i < 12 {
			dsModels[id] = map[string]any{
				"cost":       map[string]any{"input": 0.5, "output": 1.0},
				"modalities": map[string]any{"output": []string{"text"}},
			}
		}
	}
	liveBytes, err := marshalPack(outputPack{
		SchemaVersion: "1",
		PackVersion:   "2026-12-23",
		GeneratedAt:   "2026-12-23T03:17:00Z",
		Currency:      "USD",
		Models:        baseModels,
	})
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

	liveBytes, err := marshalPack(outputPack{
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
	})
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
