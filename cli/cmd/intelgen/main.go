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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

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

var (
	providerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

	nonChatSubstrings = []string{
		"-tts",
		"-image",
		"-embedding",
		"-embed",
		"-whisper",
		"-transcribe",
		"-realtime",
		"-audio",
		"-live-preview",
		"text-embedding",
		"dall-e",
		"voxtral",
	}

	nonChatPrefixes = []string{
		"tts-",
		"whisper-",
		"sora-",
		"imagen-",
		"veo-",
	}
)

type curatedFile struct {
	SchemaVersion string                  `json:"schema_version"`
	AutoProviders []string                `json:"auto_providers,omitempty"`
	Models        map[string]curatedModel `json:"models"`
}

type curatedModel struct {
	Provider                string           `json:"provider"`
	Tier                    string           `json:"tier"`
	Upstream                *curatedUpstream `json:"upstream,omitempty"`
	StaticPrice             *priceFields     `json:"static_price,omitempty"`
	SupportsPromptCaching   bool             `json:"supports_prompt_caching,omitempty"`
	SupportsBatch           bool             `json:"supports_batch,omitempty"`
	DefaultBatchDiscountPct *float64         `json:"default_batch_discount_pct,omitempty"`
	LosslessReplacement     string           `json:"lossless_replacement,omitempty"`
	DowngradeCandidates     []string         `json:"downgrade_candidates,omitempty"`
	Overrides               *modelOverrides  `json:"overrides,omitempty"`
}

type curatedUpstream struct {
	ModelsDev string `json:"models_dev,omitempty"`
	LiteLLM   string `json:"litellm,omitempty"`
}

type priceFields struct {
	InputPer1M       *float64 `json:"input_per_1m,omitempty"`
	OutputPer1M      *float64 `json:"output_per_1m,omitempty"`
	CachedInputPer1M *float64 `json:"cached_input_per_1m,omitempty"`
	CacheWritePer1M  *float64 `json:"cache_write_per_1m,omitempty"`
}

type modelOverrides struct {
	InputPer1M            *float64 `json:"input_per_1m,omitempty"`
	OutputPer1M           *float64 `json:"output_per_1m,omitempty"`
	CachedInputPer1M      *float64 `json:"cached_input_per_1m,omitempty"`
	CacheWritePer1M       *float64 `json:"cache_write_per_1m,omitempty"`
	SupportsPromptCaching *bool    `json:"supports_prompt_caching,omitempty"`
	SupportsBatch         *bool    `json:"supports_batch,omitempty"`
	BatchDiscountPct      *float64 `json:"batch_discount_pct,omitempty"`
}

type outputPack struct {
	SchemaVersion string                     `json:"schema_version"`
	PackVersion   string                     `json:"pack_version"`
	GeneratedAt   string                     `json:"generated_at"`
	Currency      string                     `json:"currency"`
	Models        map[string]outputModelSpec `json:"models"`
}

type outputModelSpec struct {
	Provider              string   `json:"provider"`
	Tier                  string   `json:"tier"`
	InputPer1M            float64  `json:"input_per_1m"`
	OutputPer1M           float64  `json:"output_per_1m"`
	CachedInputPer1M      *float64 `json:"cached_input_per_1m,omitempty"`
	CacheWritePer1M       *float64 `json:"cache_write_per_1m,omitempty"`
	SupportsPromptCaching bool     `json:"supports_prompt_caching,omitempty"`
	SupportsBatch         bool     `json:"supports_batch,omitempty"`
	BatchDiscountPct      *float64 `json:"batch_discount_pct,omitempty"`
	LosslessReplacement   string   `json:"lossless_replacement,omitempty"`
	DowngradeCandidates   []string `json:"downgrade_candidates,omitempty"`
}

type modelsDevProvider struct {
	Models map[string]modelsDevModel `json:"models"`
}

type modelsDevModel struct {
	Cost       *modelsDevCost       `json:"cost"`
	Modalities *modelsDevModalities `json:"modalities,omitempty"`
}

type modelsDevModalities struct {
	Input  []string `json:"input,omitempty"`
	Output []string `json:"output,omitempty"`
}

type modelsDevCost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

type liteLLMEntry struct {
	InputCostPerToken           *float64 `json:"input_cost_per_token"`
	OutputCostPerToken          *float64 `json:"output_cost_per_token"`
	CacheReadInputTokenCost     *float64 `json:"cache_read_input_token_cost"`
	CacheCreationInputTokenCost *float64 `json:"cache_creation_input_token_cost"`
	InputCostPerTokenBatches    *float64 `json:"input_cost_per_token_batches"`
	OutputCostPerTokenBatches   *float64 `json:"output_cost_per_token_batches"`
}

type modelDiff struct {
	ModelID string
	Kind    string // "added", "removed", "changed"
	Details []string
}

type runStats struct {
	total          int
	curated        int
	auto           int
	dual           int
	single         int
	static         int
	overrides      int
	skippedAuto    []string
	providerCounts map[string]int
}

type config struct {
	curatedPath   string
	modelsDevURL  string
	liteLLMURL    string
	liveURL       string
	outPath       string
	reportOutPath string
	maxJumpPct    float64
	maxSourceDiff float64
	maxDropPct    float64
	now           func() time.Time
	httpClient    *http.Client
}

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

	var mdev map[string]modelsDevProvider
	if needsModelsDev(curated) {
		raw, _, err := fetchResource(cfg.modelsDevURL, cfg.httpClient)
		if err != nil {
			return "", fmt.Errorf("fetch models.dev (%s): %w", cfg.modelsDevURL, err)
		}
		if err := json.Unmarshal(raw, &mdev); err != nil {
			return "", fmt.Errorf("decode models.dev JSON: %w", err)
		}
	}

	var liteLLM map[string]json.RawMessage
	if needsLiteLLM(curated) {
		raw, _, err := fetchResource(cfg.liteLLMURL, cfg.httpClient)
		if err != nil {
			return "", fmt.Errorf("fetch litellm (%s): %w", cfg.liteLLMURL, err)
		}
		if err := json.Unmarshal(raw, &liteLLM); err != nil {
			return "", fmt.Errorf("decode litellm JSON: %w", err)
		}
	}

	baselinePack, liveBytes, baselineLabel := loadBaseline(cfg.liveURL, cfg.httpClient)
	haveLive := len(liveBytes) > 0

	modelIDs := make([]string, 0, len(curated.Models))
	for id := range curated.Models {
		modelIDs = append(modelIDs, id)
	}
	sort.Strings(modelIDs)

	outModels := make(map[string]outputModelSpec, len(modelIDs))
	var anomalies []string
	var skippedAuto []string
	dualCount, singleCount, staticCount, overrideCount, autoCount := 0, 0, 0, 0, 0

	for _, id := range modelIDs {
		cm := curated.Models[id]
		hasPriceOverride := cm.Overrides != nil && (cm.Overrides.InputPer1M != nil || cm.Overrides.OutputPer1M != nil)
		if hasPriceOverride {
			overrideCount++
		}

		spec := outputModelSpec{
			Provider:              cm.Provider,
			Tier:                  cm.Tier,
			SupportsPromptCaching: cm.SupportsPromptCaching,
			SupportsBatch:         cm.SupportsBatch,
			BatchDiscountPct:      cloneFloatPtr(cm.DefaultBatchDiscountPct),
			LosslessReplacement:   cm.LosslessReplacement,
			DowngradeCandidates:   append([]string(nil), cm.DowngradeCandidates...),
		}

		var resolved bool
		var modelAnoms []string

		if hasPriceOverride && cm.Overrides.InputPer1M != nil && cm.Overrides.OutputPer1M != nil {
			spec.InputPer1M = round6(*cm.Overrides.InputPer1M)
			spec.OutputPer1M = round6(*cm.Overrides.OutputPer1M)
			spec.CachedInputPer1M = round6Ptr(cm.Overrides.CachedInputPer1M)
			spec.CacheWritePer1M = round6Ptr(cm.Overrides.CacheWritePer1M)
			if cm.Overrides.SupportsPromptCaching != nil {
				spec.SupportsPromptCaching = *cm.Overrides.SupportsPromptCaching
			}
			if cm.Overrides.SupportsBatch != nil {
				spec.SupportsBatch = *cm.Overrides.SupportsBatch
			}
			if cm.Overrides.BatchDiscountPct != nil {
				spec.BatchDiscountPct = cloneFloatPtr(cm.Overrides.BatchDiscountPct)
			}
			resolved = true
		} else if cm.StaticPrice != nil {
			staticCount++
			if cm.StaticPrice.InputPer1M == nil || cm.StaticPrice.OutputPer1M == nil {
				modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: static_price missing input_per_1m or output_per_1m", id))
			} else {
				spec.InputPer1M = round6(*cm.StaticPrice.InputPer1M)
				spec.OutputPer1M = round6(*cm.StaticPrice.OutputPer1M)
				spec.CachedInputPer1M = round6Ptr(cm.StaticPrice.CachedInputPer1M)
				spec.CacheWritePer1M = round6Ptr(cm.StaticPrice.CacheWritePer1M)
				resolved = true
			}
		} else if cm.Upstream != nil && (cm.Upstream.ModelsDev != "" || cm.Upstream.LiteLLM != "") {
			hasMDKey := cm.Upstream.ModelsDev != ""
			hasLLKey := cm.Upstream.LiteLLM != ""

			var mdCost *modelsDevCost
			var mdErr error
			if hasMDKey {
				mdCost, mdErr = lookupModelsDev(mdev, cm.Upstream.ModelsDev)
			}

			var llEntry *liteLLMEntry
			var llErr error
			if hasLLKey {
				llEntry, llErr = lookupLiteLLM(liteLLM, cm.Upstream.LiteLLM)
			}

			switch {
			case hasMDKey && hasLLKey:
				dualCount++
				if mdErr != nil {
					modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: models.dev lookup failed (%s): %v", id, cm.Upstream.ModelsDev, mdErr))
				}
				if llErr != nil {
					modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: litellm lookup failed (%s): %v", id, cm.Upstream.LiteLLM, llErr))
				}
				if mdErr == nil && llErr == nil {
					mdIn := round6(*mdCost.Input)
					mdOut := round6(*mdCost.Output)
					llIn := round6(*llEntry.InputCostPerToken * 1_000_000)
					llOut := round6(*llEntry.OutputCostPerToken * 1_000_000)

					if !hasPriceOverride {
						if diff := symRelDiffPct(mdIn, llIn); diff > cfg.maxSourceDiff {
							modelAnoms = append(modelAnoms, fmt.Sprintf(
								"`%s`: dual-source input_per_1m mismatch %.2f%% > %.2f%% (models.dev=$%g vs litellm=$%g)",
								id, diff, cfg.maxSourceDiff, mdIn, llIn,
							))
						}
						if diff := symRelDiffPct(mdOut, llOut); diff > cfg.maxSourceDiff {
							modelAnoms = append(modelAnoms, fmt.Sprintf(
								"`%s`: dual-source output_per_1m mismatch %.2f%% > %.2f%% (models.dev=$%g vs litellm=$%g)",
								id, diff, cfg.maxSourceDiff, mdOut, llOut,
							))
						}
					}

					// Prefer models.dev base prices; supplement missing cache fields and batch info from LiteLLM.
					spec.InputPer1M = mdIn
					spec.OutputPer1M = mdOut
					if mdCost.CacheRead != nil {
						v := round6(*mdCost.CacheRead)
						spec.CachedInputPer1M = &v
					} else if llEntry.CacheReadInputTokenCost != nil {
						v := round6(*llEntry.CacheReadInputTokenCost * 1_000_000)
						spec.CachedInputPer1M = &v
					}
					if mdCost.CacheWrite != nil {
						v := round6(*mdCost.CacheWrite)
						spec.CacheWritePer1M = &v
					} else if llEntry.CacheCreationInputTokenCost != nil {
						v := round6(*llEntry.CacheCreationInputTokenCost * 1_000_000)
						spec.CacheWritePer1M = &v
					}
					applyLiteLLMBatch(&spec, llEntry)
					resolved = true
				}
			case hasMDKey:
				singleCount++
				if mdErr != nil {
					modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: models.dev lookup failed (%s): %v", id, cm.Upstream.ModelsDev, mdErr))
				} else {
					spec.InputPer1M = round6(*mdCost.Input)
					spec.OutputPer1M = round6(*mdCost.Output)
					if mdCost.CacheRead != nil {
						v := round6(*mdCost.CacheRead)
						spec.CachedInputPer1M = &v
					}
					if mdCost.CacheWrite != nil {
						v := round6(*mdCost.CacheWrite)
						spec.CacheWritePer1M = &v
					}
					resolved = true
				}
			case hasLLKey:
				singleCount++
				if llErr != nil {
					modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: litellm lookup failed (%s): %v", id, cm.Upstream.LiteLLM, llErr))
				} else {
					spec.InputPer1M = round6(*llEntry.InputCostPerToken * 1_000_000)
					spec.OutputPer1M = round6(*llEntry.OutputCostPerToken * 1_000_000)
					if llEntry.CacheReadInputTokenCost != nil {
						v := round6(*llEntry.CacheReadInputTokenCost * 1_000_000)
						spec.CachedInputPer1M = &v
					}
					if llEntry.CacheCreationInputTokenCost != nil {
						v := round6(*llEntry.CacheCreationInputTokenCost * 1_000_000)
						spec.CacheWritePer1M = &v
					}
					applyLiteLLMBatch(&spec, llEntry)
					resolved = true
				}
			}
		} else {
			modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: no upstream, static_price, or complete overrides configured", id))
		}

		// Apply partial manual overrides when upstream/static data was also loaded.
		if resolved && cm.Overrides != nil {
			if cm.Overrides.InputPer1M != nil {
				spec.InputPer1M = round6(*cm.Overrides.InputPer1M)
			}
			if cm.Overrides.OutputPer1M != nil {
				spec.OutputPer1M = round6(*cm.Overrides.OutputPer1M)
			}
			if cm.Overrides.CachedInputPer1M != nil {
				spec.CachedInputPer1M = round6Ptr(cm.Overrides.CachedInputPer1M)
			}
			if cm.Overrides.CacheWritePer1M != nil {
				spec.CacheWritePer1M = round6Ptr(cm.Overrides.CacheWritePer1M)
			}
			if cm.Overrides.SupportsPromptCaching != nil {
				spec.SupportsPromptCaching = *cm.Overrides.SupportsPromptCaching
			}
			if cm.Overrides.SupportsBatch != nil {
				spec.SupportsBatch = *cm.Overrides.SupportsBatch
			}
			if cm.Overrides.BatchDiscountPct != nil {
				spec.BatchDiscountPct = cloneFloatPtr(cm.Overrides.BatchDiscountPct)
			}
		}

		if resolved {
			// Gate 3a: price sanity checks.
			if spec.InputPer1M <= 0 {
				modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: input_per_1m must be > 0 (got %g)", id, spec.InputPer1M))
			}
			if spec.OutputPer1M <= 0 {
				modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: output_per_1m must be > 0 (got %g)", id, spec.OutputPer1M))
			}
			if spec.CachedInputPer1M != nil && *spec.CachedInputPer1M > spec.InputPer1M {
				modelAnoms = append(modelAnoms, fmt.Sprintf(
					"`%s`: cached_input_per_1m ($%g) exceeds input_per_1m ($%g)",
					id, *spec.CachedInputPer1M, spec.InputPer1M,
				))
			}

			// Gate 3b: price jump circuit breaker vs baseline.
			if !hasPriceOverride {
				modelAnoms = append(modelAnoms, checkPriceJump(id, spec, baselinePack, cfg.maxJumpPct)...)
			}

			outModels[id] = spec
		}

		anomalies = append(anomalies, modelAnoms...)
	}

	// Auto-ingestion pass across curated.AutoProviders in declared order.
	// Curated models already in outModels always win; earlier providers win on collisions.
	for _, rawProv := range curated.AutoProviders {
		prov := strings.ToLower(strings.TrimSpace(rawProv))
		mdProv, ok := mdev[prov]
		if !ok {
			mdProv, ok = mdev[rawProv]
		}
		if !ok {
			anomalies = append(anomalies, fmt.Sprintf("auto_provider %q not found in models.dev", prov))
			continue
		}

		autoIDs := make([]string, 0, len(mdProv.Models))
		for id := range mdProv.Models {
			autoIDs = append(autoIDs, id)
		}
		sort.Strings(autoIDs)

		for _, id := range autoIDs {
			if _, exists := outModels[id]; exists {
				continue
			}
			m := mdProv.Models[id]
			if !isAutoTextModel(id, m) {
				continue
			}
			idLen := utf8.RuneCountInString(id)
			if idLen < 1 || idLen > 128 {
				skippedAuto = append(skippedAuto, fmt.Sprintf("`%s/%s`: model ID length %d outside [1,128]", prov, id, idLen))
				continue
			}

			if m.Cost.CacheRead != nil && (*m.Cost.CacheRead < 0 || *m.Cost.CacheRead > *m.Cost.Input) {
				skippedAuto = append(skippedAuto, fmt.Sprintf(
					"`%s/%s`: invalid cache_read ($%g) relative to input ($%g)",
					prov, id, *m.Cost.CacheRead, *m.Cost.Input,
				))
				continue
			}
			if m.Cost.CacheWrite != nil && *m.Cost.CacheWrite < 0 {
				skippedAuto = append(skippedAuto, fmt.Sprintf(
					"`%s/%s`: negative cache_write ($%g)",
					prov, id, *m.Cost.CacheWrite,
				))
				continue
			}

			in := round6(*m.Cost.Input)
			out := round6(*m.Cost.Output)
			spec := outputModelSpec{
				Provider:    prov,
				Tier:        assignAutoTier(id, out),
				InputPer1M:  in,
				OutputPer1M: out,
			}
			if m.Cost.CacheRead != nil && *m.Cost.CacheRead > 0 && *m.Cost.CacheRead < *m.Cost.Input {
				spec.CachedInputPer1M = round6Ptr(m.Cost.CacheRead)
				spec.SupportsPromptCaching = true
			}
			if m.Cost.CacheWrite != nil && *m.Cost.CacheWrite > 0 {
				spec.CacheWritePer1M = round6Ptr(m.Cost.CacheWrite)
			}

			// Enrich Batch API discount from LiteLLM when available.
			if len(liteLLM) > 0 {
				candidates := []string{id, prov + "/" + id}
				if prov == "google" {
					candidates = append(candidates, "gemini/"+id)
				}
				for _, key := range candidates {
					if llEntry, err := lookupLiteLLM(liteLLM, key); err == nil {
						applyLiteLLMBatch(&spec, llEntry)
						break
					}
				}
			}

			// Enforce price jump circuit breaker on existing auto-ingested models.
			anomalies = append(anomalies, checkPriceJump(id, spec, baselinePack, cfg.maxJumpPct)...)

			outModels[id] = spec
			autoCount++
		}
	}

	// Pack-level model count drop circuit breaker.
	if baselinePack != nil && len(baselinePack.Models) >= minBaselineForDropGuard {
		prevCount := len(baselinePack.Models)
		nextCount := len(outModels)
		dropPct := (float64(prevCount-nextCount) / float64(prevCount)) * 100.0
		if dropPct > cfg.maxDropPct {
			anomalies = append(anomalies, fmt.Sprintf(
				"total model count dropped %.2f%% > %.2f%% (%d -> %d)",
				dropPct, cfg.maxDropPct, prevCount, nextCount,
			))
		}
	}

	stats := runStats{
		total:          len(outModels),
		curated:        len(modelIDs),
		auto:           autoCount,
		dual:           dualCount,
		single:         singleCount,
		static:         staticCount,
		overrides:      overrideCount,
		skippedAuto:    skippedAuto,
		providerCounts: countByProvider(outModels),
	}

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

	// Pack size guardrail matching CLI HTTP response cap.
	if len(candidateBytes) > intel.MaxResponseBytes {
		anomalies = append(anomalies, fmt.Sprintf(
			"pack size %d exceeds max %d bytes",
			len(candidateBytes), intel.MaxResponseBytes,
		))
	}

	// Gate 3c: strict validation against cli/internal/intel.Parse.
	if _, err := intel.Parse(candidateBytes); err != nil {
		anomalies = append(anomalies, fmt.Sprintf("pack schema/referential validation failed: %v", err))
	}

	diffs := diffModels(packToOutputModels(baselinePack), outModels)

	if len(anomalies) > 0 {
		report := buildBlockedReport(now, baselineLabel, cfg, stats, anomalies)
		if err := writeReportIfRequested(cfg.reportOutPath, report); err != nil {
			return "", err
		}
		return "blocked", nil
	}

	// Gate 4: semantic diff against live bytes (preserving ETag when unchanged).
	if haveLive && reflect.DeepEqual(packToOutputModels(baselinePack), outModels) {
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

func loadCurated(path string) (*curatedFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read curated config %q: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c curatedFile
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("decode curated config %q: %w", path, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("trailing data in curated config %q", path)
	}
	if c.SchemaVersion != intel.SchemaVersionV1 {
		return nil, fmt.Errorf("unsupported curated schema_version: %q", c.SchemaVersion)
	}
	if len(c.Models) == 0 {
		return nil, errors.New("curated config has no models")
	}
	for i, raw := range c.AutoProviders {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" || len(p) > 64 || !providerPattern.MatchString(p) {
			return nil, fmt.Errorf("invalid auto_providers[%d]: %q", i, raw)
		}
	}
	return &c, nil
}

func needsModelsDev(c *curatedFile) bool {
	if len(c.AutoProviders) > 0 {
		return true
	}
	for _, m := range c.Models {
		if m.Upstream != nil && m.Upstream.ModelsDev != "" {
			return true
		}
	}
	return false
}

func needsLiteLLM(c *curatedFile) bool {
	if len(c.AutoProviders) > 0 {
		return true
	}
	for _, m := range c.Models {
		if m.Upstream != nil && m.Upstream.LiteLLM != "" {
			return true
		}
	}
	return false
}

func checkPriceJump(id string, spec outputModelSpec, baselinePack *intel.Pack, maxJumpPct float64) []string {
	if baselinePack == nil {
		return nil
	}
	prev, ok := baselinePack.Models[id]
	if !ok {
		return nil
	}
	var anoms []string
	if prev.InputPer1M > 0 {
		jump := relChangePct(prev.InputPer1M, spec.InputPer1M)
		if jump > maxJumpPct {
			anoms = append(anoms, fmt.Sprintf(
				"`%s`: input_per_1m jumped %.2f%% > %.2f%% ($%g -> $%g)",
				id, jump, maxJumpPct, prev.InputPer1M, spec.InputPer1M,
			))
		}
	}
	if prev.OutputPer1M > 0 {
		jump := relChangePct(prev.OutputPer1M, spec.OutputPer1M)
		if jump > maxJumpPct {
			anoms = append(anoms, fmt.Sprintf(
				"`%s`: output_per_1m jumped %.2f%% > %.2f%% ($%g -> $%g)",
				id, jump, maxJumpPct, prev.OutputPer1M, spec.OutputPer1M,
			))
		}
	}
	return anoms
}

func isAutoTextModel(id string, m modelsDevModel) bool {
	if m.Cost == nil || m.Cost.Input == nil || m.Cost.Output == nil {
		return false
	}
	if *m.Cost.Input <= 0 || *m.Cost.Output <= 0 {
		return false
	}
	if m.Modalities != nil && len(m.Modalities.Output) > 0 {
		hasText := false
		for _, outMod := range m.Modalities.Output {
			if strings.EqualFold(strings.TrimSpace(outMod), "text") {
				hasText = true
				break
			}
		}
		if !hasText {
			return false
		}
	}
	lower := strings.ToLower(id)
	for _, pfx := range nonChatPrefixes {
		if strings.HasPrefix(lower, pfx) {
			return false
		}
	}
	for _, sub := range nonChatSubstrings {
		if strings.Contains(lower, sub) {
			return false
		}
	}
	return true
}

func assignAutoTier(id string, outputPer1M float64) string {
	lower := strings.ToLower(id)
	for _, pfx := range []string{"o1", "o3", "o4"} {
		if lower == pfx ||
			strings.HasPrefix(lower, pfx+"-") ||
			strings.HasPrefix(lower, pfx+".") ||
			strings.HasPrefix(lower, pfx+"_") {
			return "reasoning"
		}
	}
	if strings.Contains(lower, "reasoner") || strings.Contains(lower, "-r1") {
		return "reasoning"
	}
	switch {
	case outputPer1M <= 0.6:
		return "nano"
	case outputPer1M <= 5.0:
		return "mini"
	case outputPer1M <= 15.0:
		return "mid"
	default:
		return "flagship"
	}
}

func countByProvider(models map[string]outputModelSpec) map[string]int {
	counts := make(map[string]int)
	for _, m := range models {
		counts[m.Provider]++
	}
	return counts
}

func formatProviderCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %d", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}

func fetchResource(target string, client *http.Client) ([]byte, int, error) {
	if strings.HasPrefix(target, "file://") {
		u, err := url.Parse(target)
		if err != nil {
			return nil, 0, err
		}
		data, err := os.ReadFile(u.Path)
		if err != nil {
			return nil, 0, err
		}
		return data, http.StatusOK, nil
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		ctx, cancel := context.WithTimeout(context.Background(), defaultHTTPTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBytes+1))
		if err != nil {
			return nil, resp.StatusCode, err
		}
		if len(body) > maxUpstreamBytes {
			return nil, resp.StatusCode, fmt.Errorf("response exceeded %d byte limit", maxUpstreamBytes)
		}
		return body, resp.StatusCode, nil
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, 0, err
	}
	return data, http.StatusOK, nil
}

func loadBaseline(liveURL string, client *http.Client) (pack *intel.Pack, liveBytes []byte, label string) {
	if strings.TrimSpace(liveURL) != "" {
		raw, _, err := fetchResource(liveURL, client)
		if err == nil {
			if p, parseErr := intel.Parse(raw); parseErr == nil {
				return p, raw, fmt.Sprintf("live (%s, version %s)", liveURL, p.PackVersion)
			}
		}
	}
	emb := intel.Embedded()
	return emb, nil, fmt.Sprintf("embedded (version %s)", emb.PackVersion)
}

func lookupModelsDev(mdev map[string]modelsDevProvider, key string) (*modelsDevCost, error) {
	prov, modelID, ok := strings.Cut(key, "/")
	if !ok || prov == "" || modelID == "" {
		return nil, fmt.Errorf("invalid models_dev key %q (expected provider/model)", key)
	}
	p, ok := mdev[prov]
	if !ok {
		return nil, fmt.Errorf("provider %q not found", prov)
	}
	m, ok := p.Models[modelID]
	if !ok {
		return nil, fmt.Errorf("model %q not found under provider %q", modelID, prov)
	}
	if m.Cost == nil || m.Cost.Input == nil || m.Cost.Output == nil {
		return nil, errors.New("missing cost.input or cost.output")
	}
	return m.Cost, nil
}

func lookupLiteLLM(rawMap map[string]json.RawMessage, key string) (*liteLLMEntry, error) {
	raw, ok := rawMap[key]
	if !ok {
		return nil, fmt.Errorf("model %q not found", key)
	}
	var entry liteLLMEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, fmt.Errorf("invalid entry JSON: %w", err)
	}
	if entry.InputCostPerToken == nil || entry.OutputCostPerToken == nil {
		return nil, errors.New("missing input_cost_per_token or output_cost_per_token")
	}
	return &entry, nil
}

func applyLiteLLMBatch(spec *outputModelSpec, entry *liteLLMEntry) {
	if entry == nil || entry.InputCostPerToken == nil || entry.InputCostPerTokenBatches == nil {
		return
	}
	stdIn := *entry.InputCostPerToken
	batchIn := *entry.InputCostPerTokenBatches
	if stdIn <= 0 || batchIn <= 0 || batchIn >= stdIn {
		return
	}
	disc := math.Round((1.0-batchIn/stdIn)*10000) / 100
	if disc > 0 && disc <= 100 {
		spec.SupportsBatch = true
		spec.BatchDiscountPct = &disc
	}
}

func round6(v float64) float64 {
	r := math.Round(v*1_000_000) / 1_000_000
	if r == 0 {
		return 0
	}
	return r
}

func round6Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := round6(*p)
	return &v
}

func cloneFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func symRelDiffPct(a, b float64) float64 {
	denom := math.Max(math.Abs(a), math.Abs(b))
	if denom == 0 {
		return 0
	}
	return (math.Abs(a-b) / denom) * 100.0
}

func relChangePct(oldVal, newVal float64) float64 {
	if oldVal <= 0 {
		return 0
	}
	return (math.Abs(newVal-oldVal) / oldVal) * 100.0
}

func packToOutputModels(p *intel.Pack) map[string]outputModelSpec {
	if p == nil {
		return map[string]outputModelSpec{}
	}
	out := make(map[string]outputModelSpec, len(p.Models))
	for id, m := range p.Models {
		out[id] = outputModelSpec{
			Provider:              m.Provider,
			Tier:                  m.Tier,
			InputPer1M:            round6(m.InputPer1M),
			OutputPer1M:           round6(m.OutputPer1M),
			CachedInputPer1M:      round6Ptr(m.CachedInputPer1M),
			CacheWritePer1M:       round6Ptr(m.CacheWritePer1M),
			SupportsPromptCaching: m.SupportsPromptCaching,
			SupportsBatch:         m.SupportsBatch,
			BatchDiscountPct:      round6Ptr(m.BatchDiscountPct),
			LosslessReplacement:   m.LosslessReplacement,
			DowngradeCandidates:   append([]string(nil), m.DowngradeCandidates...),
		}
	}
	return out
}

func diffModels(prev, next map[string]outputModelSpec) []modelDiff {
	keys := make(map[string]struct{}, len(prev)+len(next))
	for k := range prev {
		keys[k] = struct{}{}
	}
	for k := range next {
		keys[k] = struct{}{}
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	var diffs []modelDiff
	for _, k := range sorted {
		oldSpec, inOld := prev[k]
		newSpec, inNew := next[k]
		switch {
		case !inOld && inNew:
			diffs = append(diffs, modelDiff{
				ModelID: k,
				Kind:    "added",
				Details: []string{fmt.Sprintf("in $%g / out $%g (%s, %s)", newSpec.InputPer1M, newSpec.OutputPer1M, newSpec.Provider, newSpec.Tier)},
			})
		case inOld && !inNew:
			diffs = append(diffs, modelDiff{
				ModelID: k,
				Kind:    "removed",
				Details: []string{fmt.Sprintf("was in $%g / out $%g", oldSpec.InputPer1M, oldSpec.OutputPer1M)},
			})
		case !reflect.DeepEqual(oldSpec, newSpec):
			details := describeSpecChanges(oldSpec, newSpec)
			diffs = append(diffs, modelDiff{
				ModelID: k,
				Kind:    "changed",
				Details: details,
			})
		}
	}
	return diffs
}

func describeSpecChanges(a, b outputModelSpec) []string {
	var changes []string
	if a.Provider != b.Provider {
		changes = append(changes, fmt.Sprintf("provider: %s -> %s", a.Provider, b.Provider))
	}
	if a.Tier != b.Tier {
		changes = append(changes, fmt.Sprintf("tier: %s -> %s", a.Tier, b.Tier))
	}
	if a.InputPer1M != b.InputPer1M {
		changes = append(changes, fmt.Sprintf("input_per_1m: $%g -> $%g", a.InputPer1M, b.InputPer1M))
	}
	if a.OutputPer1M != b.OutputPer1M {
		changes = append(changes, fmt.Sprintf("output_per_1m: $%g -> $%g", a.OutputPer1M, b.OutputPer1M))
	}
	if !floatPtrEqual(a.CachedInputPer1M, b.CachedInputPer1M) {
		changes = append(changes, fmt.Sprintf("cached_input_per_1m: %s -> %s", fmtFloatPtr(a.CachedInputPer1M), fmtFloatPtr(b.CachedInputPer1M)))
	}
	if !floatPtrEqual(a.CacheWritePer1M, b.CacheWritePer1M) {
		changes = append(changes, fmt.Sprintf("cache_write_per_1m: %s -> %s", fmtFloatPtr(a.CacheWritePer1M), fmtFloatPtr(b.CacheWritePer1M)))
	}
	if a.SupportsPromptCaching != b.SupportsPromptCaching {
		changes = append(changes, fmt.Sprintf("supports_prompt_caching: %t -> %t", a.SupportsPromptCaching, b.SupportsPromptCaching))
	}
	if a.SupportsBatch != b.SupportsBatch {
		changes = append(changes, fmt.Sprintf("supports_batch: %t -> %t", a.SupportsBatch, b.SupportsBatch))
	}
	if !floatPtrEqual(a.BatchDiscountPct, b.BatchDiscountPct) {
		changes = append(changes, fmt.Sprintf("batch_discount_pct: %s -> %s", fmtPlainFloatPtr(a.BatchDiscountPct), fmtPlainFloatPtr(b.BatchDiscountPct)))
	}
	if a.LosslessReplacement != b.LosslessReplacement {
		changes = append(changes, fmt.Sprintf("lossless_replacement: %q -> %q", a.LosslessReplacement, b.LosslessReplacement))
	}
	if !reflect.DeepEqual(a.DowngradeCandidates, b.DowngradeCandidates) {
		changes = append(changes, fmt.Sprintf("downgrade_candidates: %v -> %v", a.DowngradeCandidates, b.DowngradeCandidates))
	}
	return changes
}

func floatPtrEqual(a, b *float64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func fmtFloatPtr(p *float64) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprintf("$%g", *p)
}

func fmtPlainFloatPtr(p *float64) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprintf("%g%%", *p)
}

func marshalPack(p outputPack) ([]byte, error) {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal intel pack: %w", err)
	}
	return append(b, '\n'), nil
}

func writeFileAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ashline-intelgen-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

func writeReportIfRequested(path, content string) error {
	if path == "" {
		return nil
	}
	return writeFileAtomic(path, []byte(content))
}

func writeStatsSection(b *strings.Builder, stats runStats) {
	fmt.Fprintf(b, "- **Models:** %d total (%d curated [%d dual-source, %d single-source, %d static, %d override], %d auto-ingested)\n",
		stats.total, stats.curated, stats.dual, stats.single, stats.static, stats.overrides, stats.auto)
	fmt.Fprintf(b, "- **Providers:** %s\n", formatProviderCounts(stats.providerCounts))
	if len(stats.skippedAuto) > 0 {
		fmt.Fprintf(b, "- **Skipped malformed auto-ingested entries (%d):**\n", len(stats.skippedAuto))
		for _, s := range stats.skippedAuto {
			fmt.Fprintf(b, "  - %s\n", s)
		}
	}
}

func buildUnchangedReport(now time.Time, baselineLabel, packVersion string, stats runStats) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Model Intelligence Update — Unchanged\n\n")
	fmt.Fprintf(&b, "- **Checked at (UTC):** `%s`\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Baseline:** %s\n", baselineLabel)
	fmt.Fprintf(&b, "- **Pack version (preserved):** `%s`\n", packVersion)
	writeStatsSection(&b, stats)
	fmt.Fprintf(&b, "- **Result:** Semantic model data matches live pack; original bytes preserved for stable ETag.\n")
	return b.String()
}

func buildChangedReport(now time.Time, baselineLabel, packVersion string, stats runStats, diffs []modelDiff) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Model Intelligence Update — Changed\n\n")
	fmt.Fprintf(&b, "- **Generated at (UTC):** `%s`\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Baseline:** %s\n", baselineLabel)
	fmt.Fprintf(&b, "- **New pack version:** `%s`\n", packVersion)
	writeStatsSection(&b, stats)
	b.WriteByte('\n')

	if len(diffs) == 0 {
		fmt.Fprintf(&b, "No semantic model changes relative to baseline (initial live pack bootstrap).\n")
		return b.String()
	}

	fmt.Fprintf(&b, "| Model | Change | Details |\n")
	fmt.Fprintf(&b, "| --- | --- | --- |\n")
	for _, d := range diffs {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", d.ModelID, d.Kind, strings.Join(d.Details, "; "))
	}
	return b.String()
}

func buildBlockedReport(now time.Time, baselineLabel string, cfg config, stats runStats, anomalies []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Model Intelligence Update — BLOCKED\n\n")
	fmt.Fprintf(&b, "- **Checked at (UTC):** `%s`\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Baseline:** %s\n", baselineLabel)
	fmt.Fprintf(&b, "- **Thresholds:** cross-source diff `<= %.2f%%`, price jump `<= %.2f%%`, max model drop `<= %.2f%%`\n",
		cfg.maxSourceDiff, cfg.maxJumpPct, cfg.maxDropPct)
	writeStatsSection(&b, stats)
	fmt.Fprintf(&b, "- **Anomalies (%d):**\n\n", len(anomalies))
	for _, a := range anomalies {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	fmt.Fprintf(&b, "\nNo publishable JSON artifact was written. Review the anomalies above or apply an explicit override in `intel/curated.v1.json` if a price change is legitimate.\n")
	return b.String()
}
