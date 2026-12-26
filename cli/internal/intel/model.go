// Package intel loads, validates, caches, and queries versioned pull-only
// Ashline model intelligence packs conforming to schema/intel.v1.json.
package intel

import (
	"regexp"
	"strings"
	"time"
)

const (
	// SchemaVersionV1 is the only supported intelligence pack schema version.
	SchemaVersionV1 = "1"
	// CurrencyUSD is the only supported currency in schema v1.
	CurrencyUSD = "USD"
	// DefaultURL is the default pull-only location for the latest v1 pack.
	DefaultURL = "https://jacqueskang.github.io/ashline/intel/v1/models.json"
	// DefaultTTL is the local cache freshness duration before checking upstream.
	DefaultTTL = 24 * time.Hour
	// DefaultTimeout is the maximum duration for a single pull request.
	DefaultTimeout = 3 * time.Second
	// MaxResponseBytes bounds the maximum accepted HTTP response body (2 MiB).
	MaxResponseBytes = 2 << 20
	// UserAgent is the generic User-Agent sent on pull-only requests.
	UserAgent = "ashline-cli/0.2.5"

	cacheFileName = "intel.v1.json"
	metaFileName  = "intel.v1.meta.json"
)

// Source identifies where the loaded intelligence pack originated.
type Source string

const (
	SourceEmbedded Source = "embedded"
	SourceCached   Source = "cached"
	SourcePulled   Source = "pulled"
	SourceFile     Source = "file"
)

var snapshotSuffixPattern = regexp.MustCompile(`(?:-\d{4}-\d{2}-\d{2}|-\d{8}|-latest)$`)

// ModelSpec describes pricing, caching/batching capabilities, and model
// replacement hints for a single model ID.
type ModelSpec struct {
	Provider              string
	Tier                  string
	InputPer1M            float64
	OutputPer1M           float64
	CachedInputPer1M      *float64
	CacheWritePer1M       *float64
	SupportsPromptCaching bool
	SupportsBatch         bool
	BatchDiscountPct      *float64
	LosslessReplacement   string
	DowngradeCandidates   []string
}

// Pack is a validated model intelligence pack (v1).
type Pack struct {
	SchemaVersion string
	PackVersion   string
	GeneratedAt   time.Time
	Currency      string
	Models        map[string]ModelSpec
}

// Info summarizes the intelligence pack version and origin for reports.
type Info struct {
	PackVersion string `json:"pack_version"`
	GeneratedAt string `json:"generated_at"`
	Source      Source `json:"source"`
}

// Info builds a report-friendly summary for this pack.
func (p *Pack) Info(source Source) Info {
	return Info{
		PackVersion: p.PackVersion,
		GeneratedAt: p.GeneratedAt.UTC().Format(time.RFC3339),
		Source:      source,
	}
}

// LookupCanonical resolves model to a canonical pack model ID and ModelSpec
// without mutating caller event records. Resolution priority:
//  1. Exact match on model.
//  2. Lowercased, trimmed exact match.
//  3. Lowercased, trimmed match after stripping a trailing snapshot suffix
//     (-YYYY-MM-DD, -YYYYMMDD, or -latest).
//  4. If a gateway prefix is present (contains '/'), repeat exact and
//     suffix-stripped lookup on the segment after the last '/'.
func (p *Pack) LookupCanonical(model string) (canonicalID string, spec ModelSpec, ok bool) {
	if p == nil {
		return "", ModelSpec{}, false
	}
	if spec, ok := p.Models[model]; ok {
		return model, spec, true
	}

	norm := strings.ToLower(strings.TrimSpace(model))
	if norm == "" {
		return "", ModelSpec{}, false
	}
	if spec, ok := p.Models[norm]; ok {
		return norm, spec, true
	}
	if stripped := snapshotSuffixPattern.ReplaceAllString(norm, ""); stripped != norm && stripped != "" {
		if spec, ok := p.Models[stripped]; ok {
			return stripped, spec, true
		}
	}

	if idx := strings.LastIndexByte(norm, '/'); idx >= 0 && idx+1 < len(norm) {
		base := norm[idx+1:]
		if spec, ok := p.Models[base]; ok {
			return base, spec, true
		}
		if stripped := snapshotSuffixPattern.ReplaceAllString(base, ""); stripped != base && stripped != "" {
			if spec, ok := p.Models[stripped]; ok {
				return stripped, spec, true
			}
		}
	}

	return "", ModelSpec{}, false
}

// Lookup returns the ModelSpec for model if present (including normalized
// snapshot date suffixes and gateway prefixes).
func (p *Pack) Lookup(model string) (ModelSpec, bool) {
	_, spec, ok := p.LookupCanonical(model)
	return spec, ok
}

// EstimateCost calculates the estimated USD cost for a single call without
// separate cache-write token accounting. If tokensCached exceeds tokensIn, it
// is clamped to tokensIn. When cached pricing is absent, cached tokens are
// billed at InputPer1M.
func (p *Pack) EstimateCost(model string, tokensIn, tokensOut, tokensCached int64) (cost float64, priced bool) {
	return p.EstimateCostDetailed(model, tokensIn, tokensOut, tokensCached, 0)
}

// EstimateCostDetailed calculates the estimated USD cost for a single call,
// accounting for both prompt cache reads (tokensCached) and prompt cache writes
// (tokensCacheWrite) within the total tokensIn budget. When cache pricing is
// absent on a model spec, those tokens fall back to InputPer1M.
func (p *Pack) EstimateCostDetailed(model string, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) (cost float64, priced bool) {
	spec, ok := p.Lookup(model)
	if !ok {
		return 0, false
	}
	return EstimateCostForSpecDetailed(spec, tokensIn, tokensOut, tokensCached, tokensCacheWrite), true
}

// EstimateCostForSpec calculates the estimated USD cost using spec without
// separate cache-write token accounting.
func EstimateCostForSpec(spec ModelSpec, tokensIn, tokensOut, tokensCached int64) float64 {
	return EstimateCostForSpecDetailed(spec, tokensIn, tokensOut, tokensCached, 0)
}

// EstimateCostForSpecDetailed calculates the estimated USD cost using spec,
// clamping tokensCached and tokensCacheWrite so that
// uncachedIn = max(0, tokensIn - tokensCached - tokensCacheWrite).
func EstimateCostForSpecDetailed(spec ModelSpec, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) float64 {
	if tokensIn < 0 {
		tokensIn = 0
	}
	if tokensOut < 0 {
		tokensOut = 0
	}
	if tokensCached < 0 {
		tokensCached = 0
	}
	if tokensCached > tokensIn {
		tokensCached = tokensIn
	}
	remaining := tokensIn - tokensCached
	if tokensCacheWrite < 0 {
		tokensCacheWrite = 0
	}
	if tokensCacheWrite > remaining {
		tokensCacheWrite = remaining
	}
	uncachedIn := remaining - tokensCacheWrite

	cachedRate := spec.InputPer1M
	if spec.CachedInputPer1M != nil {
		cachedRate = *spec.CachedInputPer1M
	}
	cacheWriteRate := spec.InputPer1M
	if spec.CacheWritePer1M != nil {
		cacheWriteRate = *spec.CacheWritePer1M
	}

	return (float64(uncachedIn)*spec.InputPer1M +
		float64(tokensCached)*cachedRate +
		float64(tokensCacheWrite)*cacheWriteRate +
		float64(tokensOut)*spec.OutputPer1M) / 1_000_000.0
}
