// Package intel loads, validates, caches, and queries versioned pull-only
// Ashline model intelligence packs conforming to schema/intel.v1.json.
package intel

import (
	"regexp"
	"sort"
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
	UserAgent = "ashline-cli/0.5.0"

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
	Provider                    string
	Tier                        string
	InputPer1M                  float64
	OutputPer1M                 float64
	CachedInputPer1M            *float64
	CacheWritePer1M             *float64
	SupportsPromptCaching       bool
	SupportsBatch               bool
	BatchDiscountPct            *float64
	LosslessReplacement         string
	DowngradeCandidates         []string
	CanonicalModel              string
	RegionScope                 string
	SupportsReasoning           bool
	ReasoningEffortLevels       []string
	MinCacheTokens              *int64
	MaxContextTokens            *int64
	SupportsToolCalling         bool
	SupportsStructuredOutputs   bool
	SupportedAPIs               []string
	Status                      string
	DeprecatedDate              string
	ReleaseDate                 string
	ModelFamily                 string
	LongContextThresholdTokens  *int64
	LongContextInputPer1M       *float64
	LongContextOutputPer1M      *float64
	LongContextCachedInputPer1M *float64
	LongContextCacheWritePer1M  *float64
	BestForTags                 []string
}

// IndexedModel describes one intelligence entry for a canonical model.
type IndexedModel struct {
	ID   string
	Spec ModelSpec
}

// PricingRates contains USD prices per million tokens for one request's input
// and output token categories.
type PricingRates struct {
	InputPer1M       float64
	OutputPer1M      float64
	CachedInputPer1M float64
	CacheWritePer1M  float64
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

// LookupByProvider resolves a model using its provider before falling back to
// provider-independent lookup. Provider and model comparisons are
// case-insensitive and whitespace-trimmed. Model snapshot suffixes and gateway
// prefixes are normalized in the same way as LookupCanonical.
func (p *Pack) LookupByProvider(provider, model string) (canonicalKey string, spec ModelSpec, ok bool) {
	if p == nil {
		return "", ModelSpec{}, false
	}
	provider = normalizeLookup(provider)
	model = strings.TrimSpace(model)
	if model == "" {
		return "", ModelSpec{}, false
	}

	if id, found := p.lookupProviderID(provider, model); found {
		return id, p.Models[id], true
	}

	// A model can arrive as provider/model or gateway/provider/model. Retry
	// provider-aware lookup against the final path segment before fallback.
	base := model
	if idx := strings.LastIndexByte(base, '/'); idx >= 0 && idx+1 < len(base) {
		base = base[idx+1:]
		if id, found := p.lookupProviderID(provider, base); found {
			return id, p.Models[id], true
		}
	}

	return p.LookupCanonical(model)
}

func (p *Pack) lookupProviderID(provider, model string) (string, bool) {
	normModel := normalizeLookup(model)
	stripped := snapshotSuffixPattern.ReplaceAllString(normModel, "")
	for _, candidate := range uniqueLookupStrings(normModel, stripped) {
		if _, exists := p.Models[provider+"/"+candidate]; exists {
			return provider + "/" + candidate, true
		}
		if spec, exists := p.Models[candidate]; exists && normalizeLookup(spec.Provider) == provider {
			return candidate, true
		}
	}
	return "", false
}

// CandidatesByCanonical returns all model entries associated with a canonical
// model ID, in deterministic ID order.
func (p *Pack) CandidatesByCanonical(canonicalModel string) []IndexedModel {
	if p == nil {
		return nil
	}
	want := normalizeLookup(canonicalModel)
	if want == "" {
		return nil
	}
	candidates := make([]IndexedModel, 0)
	for id, spec := range p.Models {
		canonical := spec.CanonicalModel
		if canonical == "" {
			canonical = id
		}
		if normalizeLookup(canonical) == want {
			candidates = append(candidates, IndexedModel{ID: id, Spec: spec})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Spec.Provider != candidates[j].Spec.Provider {
			return candidates[i].Spec.Provider < candidates[j].Spec.Provider
		}
		return candidates[i].ID < candidates[j].ID
	})
	return candidates
}

func normalizeLookup(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func uniqueLookupStrings(values ...string) []string {
	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	return unique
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

// EstimateCostByProviderDetailed estimates a call using provider-specific rates
// when available, then falls back to provider-independent model lookup.
func (p *Pack) EstimateCostByProviderDetailed(provider, model string, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) (cost float64, priced bool) {
	_, spec, ok := p.LookupByProvider(provider, model)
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

// BasePricingRatesForSpec returns the model's standard rates, including the
// existing input-price fallback for cached input and cache-write tokens.
func BasePricingRatesForSpec(spec ModelSpec) PricingRates {
	cachedRate := spec.InputPer1M
	if spec.CachedInputPer1M != nil {
		cachedRate = *spec.CachedInputPer1M
	}
	cacheWriteRate := spec.InputPer1M
	if spec.CacheWritePer1M != nil {
		cacheWriteRate = *spec.CacheWritePer1M
	}
	return PricingRates{
		InputPer1M:       spec.InputPer1M,
		OutputPer1M:      spec.OutputPer1M,
		CachedInputPer1M: cachedRate,
		CacheWritePer1M:  cacheWriteRate,
	}
}

// LongContextPricingRatesForSpec returns the long-context rates for a model
// that has a complete long-context price tier. Cached input and cache-write
// rates default to the long-context uncached input rate when their specific
// tier prices are absent.
func LongContextPricingRatesForSpec(spec ModelSpec) (PricingRates, bool) {
	if spec.LongContextThresholdTokens == nil || *spec.LongContextThresholdTokens <= 0 || spec.LongContextInputPer1M == nil || spec.LongContextOutputPer1M == nil {
		return PricingRates{}, false
	}
	cachedRate := *spec.LongContextInputPer1M
	if spec.LongContextCachedInputPer1M != nil {
		cachedRate = *spec.LongContextCachedInputPer1M
	}
	cacheWriteRate := *spec.LongContextInputPer1M
	if spec.LongContextCacheWritePer1M != nil {
		cacheWriteRate = *spec.LongContextCacheWritePer1M
	}
	return PricingRates{
		InputPer1M:       *spec.LongContextInputPer1M,
		OutputPer1M:      *spec.LongContextOutputPer1M,
		CachedInputPer1M: cachedRate,
		CacheWritePer1M:  cacheWriteRate,
	}, true
}

// PricingRatesForSpec selects the per-request rates. Long-context pricing
// applies only when a single request's input is strictly above the threshold.
func PricingRatesForSpec(spec ModelSpec, tokensIn int64) PricingRates {
	base := BasePricingRatesForSpec(spec)
	long, ok := LongContextPricingRatesForSpec(spec)
	if ok && tokensIn > *spec.LongContextThresholdTokens {
		return long
	}
	return base
}

// EstimateCostForSpecBaseDetailed calculates a request cost using standard
// prices even if its input crosses a configured long-context threshold.
func EstimateCostForSpecBaseDetailed(spec ModelSpec, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) float64 {
	return EstimateCostWithRates(BasePricingRatesForSpec(spec), tokensIn, tokensOut, tokensCached, tokensCacheWrite)
}

// EstimateCostForSpecDetailed calculates a request cost using the standard or
// long-context rates selected from this request's tokensIn, clamping cached
// and cache-write tokens within the total input-token budget.
func EstimateCostForSpecDetailed(spec ModelSpec, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) float64 {
	return EstimateCostWithRates(PricingRatesForSpec(spec, tokensIn), tokensIn, tokensOut, tokensCached, tokensCacheWrite)
}

// EstimateCostWithRates calculates a request cost with explicit rates,
// clamping cached and cache-write tokens within the total input-token budget.
func EstimateCostWithRates(rates PricingRates, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) float64 {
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

	return (float64(uncachedIn)*rates.InputPer1M +
		float64(tokensCached)*rates.CachedInputPer1M +
		float64(tokensCacheWrite)*rates.CacheWritePer1M +
		float64(tokensOut)*rates.OutputPer1M) / 1_000_000.0
}
