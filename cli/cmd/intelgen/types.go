package main

import (
	"net/http"
	"time"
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
