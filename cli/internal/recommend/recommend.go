// Package recommend evaluates deterministic, zero-token optimization rules
// (Tier 1 zero-quality-risk wins and Tier 2 high-ROI downgrade candidates)
// against Ashline usage events and a model intelligence pack.
package recommend

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

const (
	unattributedFeature = "(unattributed)"

	RuleLosslessUpgrade      = "lossless_upgrade"
	RulePromptCaching        = "prompt_caching"
	RuleExcessiveRetries     = "excessive_retries"
	RuleBatchAPI             = "batch_api"
	RuleDowngradeCandidate   = "downgrade_candidate"
	RuleOverthinkingEffort   = "overthinking_effort"
	RuleDeprecatedModel      = "deprecated_model"
	RuleCrossProviderSwitch  = "cross_provider_switch"
	RuleLongContextTierCliff = "long_context_tier_cliff"
	RuleCacheWriteOverhead   = "cache_write_overhead"
)

// Options configures optional constraints for recommendation evaluation.
type Options struct {
	ExcludeProviders []string
	StayInCloud      bool
	IgnoreRules      []string
}

// Recommendation represents a single deterministic optimization suggestion.
type Recommendation struct {
	Tier          int      `json:"tier"`
	RuleCode      string   `json:"rule_code"`
	RuleID        string   `json:"rule_id"`
	Scope         string   `json:"scope"`
	Title         string   `json:"title"`
	Detail        string   `json:"detail"`
	EstSavingsUSD *float64 `json:"est_savings_usd,omitempty"`
	EstSavingsPct *float64 `json:"est_savings_pct,omitempty"`
}

type groupKey struct {
	feature  string
	provider string
	model    string
}

type groupStats struct {
	key                    groupKey
	provider               string
	calls                  int64
	tokensIn               int64
	tokensOut              int64
	effectiveCache         int64
	uncachedIn             int64
	effCached              int64
	effCacheWrite          int64
	totalRetries           int64
	errorCalls             int64
	errorCostUSD           float64
	pricedErrorCalls       int64
	streamCalls            int64
	tokensReasoning        int64
	tokensOutWithReasoning int64
	reasoningCalls         int64
	reasoningEffortCounts  map[string]int64
	maxTokensIn            int64
	usesTools              bool
	usesStructuredOutput   bool
	longContextCalls       int64
	longContextActualUSD   float64
	longContextBaseUSD     float64
	longContextUsage       map[int64]tierUsage
}

// tierUsage tracks the aggregate token mix for calls above one catalog tier
// threshold. The set of thresholds comes from the finite loaded intel pack.
type tierUsage struct {
	tokensIn         int64
	tokensOut        int64
	tokensCached     int64
	tokensCacheWrite int64
}

// Accumulator incrementally collects per-(feature, model) statistics in O(groups)
// memory and evaluates deterministic Tier 1 / Tier 2 recommendations on Build.
type Accumulator struct {
	pack                  *intel.Pack
	groups                map[groupKey]*groupStats
	longContextThresholds []int64
	excludeProviders      map[string]struct{}
	ignoreRules           map[string]struct{}
	stayInCloud           bool
}

// NewAccumulator creates a streaming recommendation accumulator.
func NewAccumulator(pack *intel.Pack) *Accumulator {
	return NewAccumulatorWithOptions(pack, Options{})
}

// NewAccumulatorWithOptions creates a streaming accumulator with recommendation
// provider constraints.
func NewAccumulatorWithOptions(pack *intel.Pack, options Options) *Accumulator {
	if pack == nil {
		pack = intel.Embedded()
	}
	excluded := make(map[string]struct{}, len(options.ExcludeProviders))
	for _, provider := range options.ExcludeProviders {
		provider = normalizeProvider(provider)
		if provider != "" {
			excluded[provider] = struct{}{}
		}
	}
	ignored := make(map[string]struct{}, len(options.IgnoreRules))
	for _, rule := range options.IgnoreRules {
		if spec, ok := LookupRule(rule); ok {
			ignored[spec.ID] = struct{}{}
		}
	}
	thresholdSet := make(map[int64]struct{})
	for _, spec := range pack.Models {
		if spec.LongContextThresholdTokens != nil && *spec.LongContextThresholdTokens > 0 {
			thresholdSet[*spec.LongContextThresholdTokens] = struct{}{}
		}
	}
	thresholds := make([]int64, 0, len(thresholdSet))
	for threshold := range thresholdSet {
		thresholds = append(thresholds, threshold)
	}
	sort.Slice(thresholds, func(i, j int) bool { return thresholds[i] < thresholds[j] })
	return &Accumulator{
		pack:                  pack,
		groups:                make(map[groupKey]*groupStats),
		longContextThresholds: thresholds,
		excludeProviders:      excluded,
		ignoreRules:           ignored,
		stayInCloud:           options.StayInCloud,
	}
}

// Add folds a single event into the accumulator without retaining the event slice.
func (a *Accumulator) Add(ev event.Event) {
	feature := unattributedFeature
	if ev.Feature != nil && *ev.Feature != "" {
		feature = *ev.Feature
	}
	k := groupKey{feature: feature, provider: ev.Provider, model: ev.Model}
	g, ok := a.groups[k]
	if !ok {
		g = &groupStats{key: k, provider: ev.Provider}
		a.groups[k] = g
	}
	g.calls++

	tokensIn := ev.TokensIn
	if tokensIn < 0 {
		tokensIn = 0
	}
	tokensOut := ev.TokensOut
	if tokensOut < 0 {
		tokensOut = 0
	}
	g.tokensIn += ev.TokensIn
	g.tokensOut += ev.TokensOut
	if tokensIn > g.maxTokensIn {
		g.maxTokensIn = tokensIn
	}
	if ev.TokensReasoning != nil && *ev.TokensReasoning >= 0 {
		g.tokensReasoning += *ev.TokensReasoning
		g.tokensOutWithReasoning += tokensOut
		g.reasoningCalls++
	}
	if ev.ReasoningEffort != nil && strings.TrimSpace(*ev.ReasoningEffort) != "" {
		if g.reasoningEffortCounts == nil {
			g.reasoningEffortCounts = make(map[string]int64)
		}
		g.reasoningEffortCounts[strings.ToLower(strings.TrimSpace(*ev.ReasoningEffort))]++
	}
	if ev.UsesTools != nil && *ev.UsesTools {
		g.usesTools = true
	}
	if ev.UsesStructuredOutput != nil && *ev.UsesStructuredOutput {
		g.usesStructuredOutput = true
	}

	var cached int64
	if ev.TokensCached != nil {
		cached = *ev.TokensCached
	}
	if cached < 0 {
		cached = 0
	}
	if cached > tokensIn {
		cached = tokensIn
	}
	g.effectiveCache += cached

	remaining := tokensIn - cached
	var cacheWrite int64
	if ev.TokensCacheWrite != nil {
		cacheWrite = *ev.TokensCacheWrite
	}
	if cacheWrite < 0 {
		cacheWrite = 0
	}
	if cacheWrite > remaining {
		cacheWrite = remaining
	}
	g.uncachedIn += remaining - cacheWrite
	g.effCached += cached
	g.effCacheWrite += cacheWrite
	a.recordTieredUsage(g, ev, tokensIn, tokensOut, cached, cacheWrite, 1)

	a.recordRetryErrorUsage(g, ev, 1)
	if ev.IsStream != nil {
		if *ev.IsStream {
			g.streamCalls++
		}
	}
}

// AddAggregate folds a synthetic workload summary of identical calls into the
// accumulator in O(1) time (used by the WASM calculator).
func (a *Accumulator) AddAggregate(ev event.Event, calls int64) {
	if calls <= 0 {
		return
	}
	feature := unattributedFeature
	if ev.Feature != nil && *ev.Feature != "" {
		feature = *ev.Feature
	}
	k := groupKey{feature: feature, provider: ev.Provider, model: ev.Model}
	g, ok := a.groups[k]
	if !ok {
		g = &groupStats{key: k, provider: ev.Provider}
		a.groups[k] = g
	}
	g.calls += calls

	tokensIn := max(ev.TokensIn, 0)
	tokensOut := max(ev.TokensOut, 0)
	g.tokensIn += ev.TokensIn * calls
	g.tokensOut += ev.TokensOut * calls
	g.maxTokensIn = max(g.maxTokensIn, tokensIn)
	if ev.TokensReasoning != nil && *ev.TokensReasoning >= 0 {
		g.tokensReasoning += *ev.TokensReasoning * calls
		g.tokensOutWithReasoning += tokensOut * calls
		g.reasoningCalls += calls
	}
	if ev.ReasoningEffort != nil && strings.TrimSpace(*ev.ReasoningEffort) != "" {
		if g.reasoningEffortCounts == nil {
			g.reasoningEffortCounts = make(map[string]int64)
		}
		g.reasoningEffortCounts[strings.ToLower(strings.TrimSpace(*ev.ReasoningEffort))] += calls
	}
	if ev.UsesTools != nil && *ev.UsesTools {
		g.usesTools = true
	}
	if ev.UsesStructuredOutput != nil && *ev.UsesStructuredOutput {
		g.usesStructuredOutput = true
	}

	cached := int64(0)
	if ev.TokensCached != nil {
		cached = max(*ev.TokensCached, 0)
	}
	cached = min(cached, tokensIn)
	g.effectiveCache += cached * calls
	remaining := tokensIn - cached
	cacheWrite := int64(0)
	if ev.TokensCacheWrite != nil {
		cacheWrite = max(*ev.TokensCacheWrite, 0)
	}
	cacheWrite = min(cacheWrite, remaining)
	g.uncachedIn += (remaining - cacheWrite) * calls
	g.effCached += cached * calls
	g.effCacheWrite += cacheWrite * calls
	a.recordTieredUsage(g, ev, tokensIn, tokensOut, cached, cacheWrite, calls)

	a.recordRetryErrorUsage(g, ev, calls)
	if ev.IsStream != nil {
		if *ev.IsStream {
			g.streamCalls += calls
		}
	}
}

// Generate evaluates all Tier 1 and Tier 2 rules over events grouped by
// (feature, model) and returns deterministically sorted recommendations.
func Generate(events []event.Event, pack *intel.Pack) []Recommendation {
	if len(events) == 0 {
		return []Recommendation{}
	}
	acc := NewAccumulator(pack)
	for _, ev := range events {
		acc.Add(ev)
	}
	return acc.Build()
}

// Build evaluates all registered Tier 1 and Tier 2 rules over the accumulated groups.
func (a *Accumulator) Build() []Recommendation {
	if len(a.groups) == 0 {
		return []Recommendation{}
	}

	recs := []Recommendation{}
	for _, g := range a.groups {
		canonicalID, spec, hasCatalog := a.pack.LookupByProvider(g.provider, g.key.model)
		ctx := &evalContext{
			pack:             a.pack,
			g:                g,
			scope:            fmt.Sprintf("%s / %s", g.key.feature, g.key.model),
			hasCatalog:       hasCatalog,
			canonicalID:      canonicalID,
			spec:             spec,
			excludeProviders: a.excludeProviders,
			stayInCloud:      a.stayInCloud,
			emitted:          make(map[string]bool),
		}
		if hasCatalog {
			ctx.currentCost = groupCost(g, spec)
		}

		for _, entry := range ruleRegistry {
			if entry.RequiresCatalog && !ctx.hasCatalog {
				continue
			}
			rec := entry.Eval(ctx)
			if rec == nil {
				continue
			}
			rec.Tier = entry.Spec.Tier
			rec.RuleID = entry.Spec.ID
			rec.RuleCode = entry.Spec.Code
			ctx.emitted[entry.Spec.ID] = true
			if _, ignored := a.ignoreRules[entry.Spec.ID]; ignored {
				continue
			}
			recs = append(recs, *rec)
		}
	}

	sort.Slice(recs, func(i, j int) bool {
		a, b := recs[i], recs[j]
		if a.Tier != b.Tier {
			return a.Tier < b.Tier
		}
		aHas, bHas := a.EstSavingsUSD != nil, b.EstSavingsUSD != nil
		if aHas != bHas {
			return aHas
		}
		if aHas && bHas && *a.EstSavingsUSD != *b.EstSavingsUSD {
			return *a.EstSavingsUSD > *b.EstSavingsUSD
		}
		if a.RuleID != b.RuleID {
			return a.RuleID < b.RuleID
		}
		return a.Scope < b.Scope
	})

	return recs
}

func (a *Accumulator) recordTieredUsage(g *groupStats, ev event.Event, tokensIn, tokensOut, cached, cacheWrite, calls int64) {
	if calls <= 0 {
		return
	}
	_, spec, ok := a.pack.LookupByProvider(ev.Provider, ev.Model)
	if !ok {
		return
	}
	for _, threshold := range a.longContextThresholds {
		if tokensIn <= threshold {
			continue
		}
		if g.longContextUsage == nil {
			g.longContextUsage = make(map[int64]tierUsage)
		}
		usage := g.longContextUsage[threshold]
		usage.tokensIn += tokensIn * calls
		usage.tokensOut += tokensOut * calls
		usage.tokensCached += cached * calls
		usage.tokensCacheWrite += cacheWrite * calls
		g.longContextUsage[threshold] = usage
	}
	if spec.LongContextThresholdTokens == nil || tokensIn <= *spec.LongContextThresholdTokens {
		return
	}
	g.longContextCalls += calls
	actual := intel.EstimateCostForSpecDetailed(spec, tokensIn, tokensOut, cached, cacheWrite)
	base := intel.EstimateCostForSpecBaseDetailed(spec, tokensIn, tokensOut, cached, cacheWrite)
	g.longContextActualUSD += actual * float64(calls)
	g.longContextBaseUSD += base * float64(calls)
}

func (a *Accumulator) recordRetryErrorUsage(g *groupStats, ev event.Event, calls int64) {
	if calls <= 0 {
		return
	}
	if ev.RetryCount != nil && *ev.RetryCount > 0 {
		g.totalRetries += *ev.RetryCount * calls
	}
	if !isErrorEvent(ev) {
		return
	}
	g.errorCalls += calls
	if ev.TokensIn <= 0 && ev.TokensOut <= 0 && !hasPositiveToken(ev.TokensCached) && !hasPositiveToken(ev.TokensCacheWrite) {
		return
	}
	var cached, cacheWrite int64
	if ev.TokensCached != nil {
		cached = *ev.TokensCached
	}
	if ev.TokensCacheWrite != nil {
		cacheWrite = *ev.TokensCacheWrite
	}
	cost, priced := a.pack.EstimateCostByProviderDetailed(ev.Provider, ev.Model, ev.TokensIn, ev.TokensOut, cached, cacheWrite)
	if !priced {
		return
	}
	g.errorCostUSD += cost * float64(calls)
	g.pricedErrorCalls += calls
}
