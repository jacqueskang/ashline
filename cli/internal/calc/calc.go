// Package calc contains the model calculator orchestration shared by native Go
// tests and the browser WebAssembly entry point.
package calc

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
)

// Request describes one monthly synthetic workload.
type Request struct {
	Model           string  `json:"model"`
	Calls           int64   `json:"calls"`
	AvgIn           int64   `json:"avg_in"`
	AvgOut          int64   `json:"avg_out"`
	CachePct        float64 `json:"cache_pct"`
	ReasoningPct    float64 `json:"reasoning_pct,omitempty"`
	ReasoningEffort string  `json:"reasoning_effort,omitempty"`
}

// CostBreakdown splits estimated usage costs by input/output category.
type CostBreakdown struct {
	TotalUSD           float64 `json:"total_usd"`
	UncachedUSD        float64 `json:"uncached_usd"`
	CachedUSD          float64 `json:"cached_usd"`
	OutputUSD          float64 `json:"output_usd"`
	ReasoningOutputUSD float64 `json:"reasoning_output_usd"`
	VisibleOutputUSD   float64 `json:"visible_output_usd"`
	TotalIn            int64   `json:"total_in"`
	TotalOut           int64   `json:"total_out"`
	TotalReasoning     int64   `json:"total_reasoning"`
}

// ProviderComparisonRow describes a monthly estimate for one hosting option.
type ProviderComparisonRow struct {
	ModelID               string   `json:"model_id"`
	Provider              string   `json:"provider"`
	RegionScope           string   `json:"region_scope,omitempty"`
	Selected              bool     `json:"selected"`
	MonthlyUSD            float64  `json:"monthly_usd"`
	DiffUSD               *float64 `json:"diff_usd,omitempty"`
	DiffPct               *float64 `json:"diff_pct,omitempty"`
	SupportsPromptCaching bool     `json:"supports_prompt_caching"`
	MinCacheTokens        *int64   `json:"min_cache_tokens,omitempty"`
	CacheBelowMinimum     bool     `json:"cache_below_minimum"`
	SupportsBatch         bool     `json:"supports_batch"`
}

// Response contains all calculator outputs produced by the Go core.
type Response struct {
	Model              string                     `json:"model"`
	Provider           string                     `json:"provider"`
	Currency           string                     `json:"currency"`
	Breakdown          CostBreakdown              `json:"breakdown"`
	TierOne            []recommend.Recommendation `json:"tier_one"`
	TierTwo            []recommend.Recommendation `json:"tier_two"`
	ProviderComparison []ProviderComparisonRow    `json:"provider_comparison"`
}

// Evaluate calculates cost, optimization suggestions, and equivalent provider
// prices for a synthetic workload in time independent of the number of calls.
func Evaluate(pack *intel.Pack, req Request) (Response, error) {
	if pack == nil {
		return Response{}, errors.New("model pack is nil")
	}
	spec, ok := pack.Models[req.Model]
	if !ok {
		_, spec, ok = pack.LookupCanonical(req.Model)
	}
	if !ok {
		return Response{}, fmt.Errorf("model %q not found", req.Model)
	}
	modelID := req.Model
	if _, exact := pack.Models[modelID]; !exact {
		modelID, _, _ = pack.LookupCanonical(req.Model)
	}
	if req.Calls < 0 || req.AvgIn < 0 || req.AvgOut < 0 {
		return Response{}, errors.New("calls and token averages must not be negative")
	}
	if math.IsNaN(req.CachePct) || math.IsInf(req.CachePct, 0) || req.CachePct < 0 || req.CachePct > 100 {
		return Response{}, errors.New("cache_pct must be between 0 and 100")
	}
	if math.IsNaN(req.ReasoningPct) || math.IsInf(req.ReasoningPct, 0) || req.ReasoningPct < 0 || req.ReasoningPct > 100 {
		return Response{}, errors.New("reasoning_pct must be between 0 and 100")
	}

	totalIn, ok := safeProduct(req.AvgIn, req.Calls)
	if !ok {
		return Response{}, errors.New("monthly input token total exceeds int64 range")
	}
	totalOut, ok := safeProduct(req.AvgOut, req.Calls)
	if !ok {
		return Response{}, errors.New("monthly output token total exceeds int64 range")
	}
	avgCached := int64(0)
	if spec.SupportsPromptCaching {
		avgCached = cachedPerCall(req.AvgIn, req.CachePct)
	}
	requestedCached, ok := safeProduct(avgCached, req.Calls)
	if !ok {
		return Response{}, errors.New("monthly cached token total exceeds int64 range")
	}
	cached := requestedCached
	if cached > totalIn {
		cached = totalIn
	}
	uncached := totalIn - cached
	cacheUSD := 0.0
	if cached > 0 {
		cacheUSD = float64(cached) * cachedRate(spec) / 1_000_000
	}
	breakdown := CostBreakdown{
		UncachedUSD: float64(uncached) * spec.InputPer1M / 1_000_000,
		CachedUSD:   cacheUSD,
		OutputUSD:   float64(totalOut) * spec.OutputPer1M / 1_000_000,
		TotalIn:     totalIn,
		TotalOut:    totalOut,
	}
	breakdown.VisibleOutputUSD = breakdown.OutputUSD

	avgReasoning := int64(0)
	if spec.SupportsReasoning && req.ReasoningPct > 0 && req.AvgOut > 0 {
		avgReasoning = cachedPerCall(req.AvgOut, req.ReasoningPct)
		totalReasoning, ok := safeProduct(avgReasoning, req.Calls)
		if !ok {
			return Response{}, errors.New("monthly reasoning token total exceeds int64 range")
		}
		if totalReasoning > totalOut {
			totalReasoning = totalOut
		}
		reasoningUSD := float64(totalReasoning) * spec.OutputPer1M / 1_000_000
		visibleUSD := breakdown.OutputUSD - reasoningUSD
		if visibleUSD < 0 {
			visibleUSD = 0
		}
		breakdown.TotalReasoning = totalReasoning
		breakdown.ReasoningOutputUSD = reasoningUSD
		breakdown.VisibleOutputUSD = visibleUSD
	}
	breakdown.TotalUSD = breakdown.UncachedUSD + breakdown.CachedUSD + breakdown.OutputUSD

	// Simulator models interactive traffic; Batch API advice is reserved for real non-streaming CLI logs.
	stream := true
	ev := event.Event{
		Provider: spec.Provider, Model: modelID, TokensIn: req.AvgIn, TokensOut: req.AvgOut,
		TokensCached: &avgCached, IsStream: &stream,
	}
	if avgReasoning > 0 {
		ev.TokensReasoning = &avgReasoning
		if effort := strings.TrimSpace(req.ReasoningEffort); effort != "" {
			ev.ReasoningEffort = &effort
		}
	}
	if spec.SupportsToolCalling {
		value := true
		ev.UsesTools = &value
	}
	if spec.SupportsStructuredOutputs {
		value := true
		ev.UsesStructuredOutput = &value
	}
	acc := recommend.NewAccumulator(pack)
	acc.AddAggregate(ev, req.Calls)

	response := Response{
		Model: modelID, Provider: spec.Provider, Currency: pack.Currency,
		Breakdown: breakdown, TierOne: []recommend.Recommendation{},
		TierTwo: []recommend.Recommendation{}, ProviderComparison: []ProviderComparisonRow{},
	}
	for _, rec := range acc.Build() {
		if rec.RuleID == recommend.RuleRetryErrorWaste || rec.RuleID == recommend.RuleCrossProviderSwitch {
			continue
		}
		rec.Title = strings.ReplaceAll(rec.Title, "(unattributed) / ", "")
		rec.Scope = strings.TrimPrefix(rec.Scope, "(unattributed) / ")
		rec.Detail = strings.Replace(rec.Detail, "(unattributed) averages ", "This workload averages ", 1)
		switch rec.Tier {
		case 1:
			response.TierOne = append(response.TierOne, rec)
		case 2:
			response.TierTwo = append(response.TierTwo, rec)
		}
	}
	comparisonReq := req
	comparisonReq.Model = modelID
	response.ProviderComparison = compareProviders(pack, comparisonReq, spec, totalIn, totalOut, breakdown.TotalUSD)
	return response, nil
}

type candidateKey struct {
	provider string
	region   string
}

func compareProviders(pack *intel.Pack, req Request, spec intel.ModelSpec, totalIn, totalOut int64, currentTotal float64) []ProviderComparisonRow {
	canonical := spec.CanonicalModel
	if canonical == "" {
		return []ProviderComparisonRow{}
	}
	workloadCached, _ := safeProduct(cachedPerCall(req.AvgIn, req.CachePct), req.Calls)
	if workloadCached > totalIn {
		workloadCached = totalIn
	}
	selectedUsable := true
	chosen := make(map[candidateKey]intel.IndexedModel)
	for _, candidate := range pack.CandidatesByCanonical(canonical) {
		if candidate.Spec.Status == "deprecated" && candidate.ID != req.Model {
			continue
		}
		provider := strings.ToLower(candidate.Spec.Provider)
		key := candidateKey{provider: provider, region: candidate.Spec.RegionScope}
		previous, exists := chosen[key]
		if !exists || candidate.ID == req.Model || (previous.ID != req.Model && len(candidate.ID) < len(previous.ID)) {
			chosen[key] = candidate
		}
	}
	providers := make(map[string]struct{})
	for key := range chosen {
		providers[key.provider] = struct{}{}
	}
	if len(providers) < 2 {
		return []ProviderComparisonRow{}
	}
	candidates := make([]intel.IndexedModel, 0, len(chosen))
	for _, candidate := range chosen {
		candidates = append(candidates, candidate)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Spec.Provider != candidates[j].Spec.Provider {
			return candidates[i].Spec.Provider < candidates[j].Spec.Provider
		}
		if candidates[i].Spec.RegionScope != candidates[j].Spec.RegionScope {
			return candidates[i].Spec.RegionScope < candidates[j].Spec.RegionScope
		}
		return candidates[i].ID < candidates[j].ID
	})
	rows := make([]ProviderComparisonRow, 0, len(candidates))
	for _, candidate := range candidates {
		candidateCached := int64(0)
		if candidate.Spec.SupportsPromptCaching {
			candidateCached = workloadCached
		}
		monthlyCached := candidateCached
		if candidate.Spec.MinCacheTokens != nil && req.AvgIn < *candidate.Spec.MinCacheTokens {
			monthlyCached = 0
		}
		monthly := intel.EstimateCostForSpecDetailed(candidate.Spec, totalIn, totalOut, monthlyCached, 0)
		row := ProviderComparisonRow{
			ModelID: candidate.ID, Provider: candidate.Spec.Provider, RegionScope: candidate.Spec.RegionScope,
			Selected: candidate.ID == req.Model, MonthlyUSD: monthly,
			SupportsPromptCaching: candidate.Spec.SupportsPromptCaching,
			MinCacheTokens:        candidate.Spec.MinCacheTokens,
			CacheBelowMinimum:     candidate.Spec.SupportsPromptCaching && candidate.Spec.MinCacheTokens != nil && req.AvgIn < *candidate.Spec.MinCacheTokens,
			SupportsBatch:         candidate.Spec.SupportsBatch,
		}
		if candidate.ID == req.Model {
			monthly = currentTotal
			row.MonthlyUSD = monthly
		}
		if selectedUsable {
			diff := monthly - currentTotal
			pct := 0.0
			if currentTotal > 0 {
				pct = diff / currentTotal * 100
			} else if monthly != currentTotal {
				row.DiffUSD, row.DiffPct = &diff, nil
				rows = append(rows, row)
				continue
			}
			if math.IsNaN(pct) || math.IsInf(pct, 0) {
				pct = 0
			}
			row.DiffUSD, row.DiffPct = &diff, &pct
		}
		rows = append(rows, row)
	}
	return rows
}

func cachedPerCall(avgIn int64, cachePct float64) int64 {
	return int64(math.Floor(float64(avgIn) * cachePct / 100))
}

func cachedRate(spec intel.ModelSpec) float64 {
	if spec.CachedInputPer1M != nil {
		return *spec.CachedInputPer1M
	}
	return spec.InputPer1M
}

func safeProduct(left, right int64) (int64, bool) {
	if left == 0 || right == 0 {
		return 0, true
	}
	if left > math.MaxInt64/right {
		return 0, false
	}
	return left * right, true
}
