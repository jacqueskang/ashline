// Package recommend evaluates deterministic, zero-token optimization rules
// (Tier 1 zero-quality-risk wins and Tier 2 high-ROI downgrade candidates)
// against Ashline usage events and a model intelligence pack.
package recommend

import (
	"fmt"
	"math"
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

	// Rule thresholds.
	cachingMinCalls        = 10
	cachingMinAvgTokensIn  = 1000.0
	cachingMaxHitRate      = 0.20
	cachingConservativePct = 0.50

	excessiveRetriesMinCalls      = 10
	excessiveRetriesMinRetryCount = 5
	excessiveRetriesMinRetryRate  = 0.15
	excessiveRetriesMinErrorCalls = 5
	excessiveRetriesMinErrorRate  = 0.05

	batchMinCalls                 = 50
	batchMaxStreamRate            = 0.50
	batchMinCostUSD               = 0.10
	downgradeMinCalls             = 10
	downgradeMaxAvgOut            = 300.0
	downgradeMinSave              = 0.30
	overthinkingMinCalls          = 10
	overthinkingMaxVisibleOut     = 150.0
	overthinkingMinShare          = 0.50
	overthinkingFallbackMinCalls  = 20
	overthinkingFallbackMaxOut    = 80.0
	crossProviderMinCalls         = 10
	crossProviderMinSavingsUSD    = 1.0
	crossProviderMinSavingsPct    = 0.15
	longContextCliffMinCalls      = 5
	longContextCliffMinSavingsUSD = 1.0
	cacheWriteOverheadMinCalls    = 10
	cacheWriteOverheadMinUSD      = 1.0
)

// Options configures optional constraints for recommendation evaluation.
type Options struct {
	ExcludeProviders []string
	StayInCloud      bool
}

// Recommendation represents a single deterministic optimization suggestion.
type Recommendation struct {
	Tier          int      `json:"tier"`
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

// Build evaluates all Tier 1 and Tier 2 rules over the accumulated groups.
func (a *Accumulator) Build() []Recommendation {
	if len(a.groups) == 0 {
		return []Recommendation{}
	}
	pack := a.pack
	groups := a.groups

	recs := []Recommendation{}
	for _, g := range groups {
		scope := fmt.Sprintf("%s / %s", g.key.feature, g.key.model)

		// Rule: Tier 1 excessive_retries. Triggering depends on observed call
		// ratios; cost is shown only for failed calls with priced token usage.
		errorRate := float64(g.errorCalls) / float64(g.calls)
		retryRate := float64(g.totalRetries) / float64(g.calls)
		highRetryRate := g.totalRetries >= excessiveRetriesMinRetryCount && retryRate >= excessiveRetriesMinRetryRate
		highErrorRate := g.errorCalls >= excessiveRetriesMinErrorCalls && errorRate >= excessiveRetriesMinErrorRate
		if g.calls >= excessiveRetriesMinCalls && (highRetryRate || highErrorRate) {
			detail := fmt.Sprintf("%d failed calls (%.1f%%) and %d retries (%.1f%% retries per call) across %d calls",
				g.errorCalls, errorRate*100, g.totalRetries, retryRate*100, g.calls)
			if g.pricedErrorCalls > 0 {
				detail += fmt.Sprintf("; token-priced failed calls (%d) cost an estimated %s", g.pricedErrorCalls, fmtUSD(g.errorCostUSD))
				if g.pricedErrorCalls < g.errorCalls {
					detail += fmt.Sprintf("; %d other failed calls without priced token counts are excluded", g.errorCalls-g.pricedErrorCalls)
				}
			} else if g.errorCalls == 0 {
				detail += "; no failed calls were observed, so no error-call cost estimate is available"
			} else {
				detail += "; failed calls had no priced token counts, so no error-call cost estimate is available"
			}
			detail += "; check 429 backoff, timeout settings, and model capacity"
			recs = append(recs, Recommendation{
				Tier:   1,
				RuleID: RuleExcessiveRetries,
				Scope:  scope,
				Title:  fmt.Sprintf("Investigate excessive retries or failures on %s", scope),
				Detail: detail,
			})
		}

		canonicalID, spec, ok := pack.LookupByProvider(g.provider, g.key.model)
		if !ok {
			continue
		}

		currentCost := groupCost(g, spec)

		// Rule: Tier 1 long_context_tier_cliff. Attribute the extra charge only
		// to individual requests that crossed this model's strict threshold.
		if spec.LongContextThresholdTokens != nil && g.longContextCalls >= longContextCliffMinCalls {
			savings := g.longContextActualUSD - g.longContextBaseUSD
			if savings >= longContextCliffMinSavingsUSD {
				share := float64(g.longContextCalls) / float64(g.calls) * 100
				pct := 0.0
				if currentCost > 0 {
					pct = savings / currentCost * 100
				}
				recs = append(recs, Recommendation{
					Tier:   1,
					RuleID: RuleLongContextTierCliff,
					Scope:  fmt.Sprintf("%s / %s/%s", g.key.feature, g.provider, g.key.model),
					Title:  fmt.Sprintf("Reduce long-context threshold crossings for %s/%s", g.provider, g.key.model),
					Detail: fmt.Sprintf("%s on %s/%s has %.1f%% (%d/%d) requests above the %d-token threshold, adding an estimated %s in long-context charges. Trim conversation history, use RAG chunking, or summarize context to keep requests below the threshold.",
						g.key.feature, g.provider, g.key.model, share, g.longContextCalls, g.calls, *spec.LongContextThresholdTokens, fmtUSD(savings)),
					EstSavingsUSD: ptrFloat(savings),
					EstSavingsPct: ptrFloat(pct),
				})
			}
		}

		// Rule: Tier 1 lossless_upgrade (evaluated before deprecated_model so
		// deprecated models with a compatible cheaper or same-price replacement
		// emit the actionable upgrade rule, and those with only a pricier
		// replacement still emit deprecated_model).
		emittedLosslessUpgrade := false
		if spec.LosslessReplacement != "" && canonicalID != spec.LosslessReplacement {
			if replSpec, replID, replOK := lookupCandidate(pack, spec.LosslessReplacement, spec.Provider); replOK && candidateCompatible(g, replSpec) {
				replCost := groupCost(g, replSpec)
				savings := currentCost - replCost
				if savings > 1e-9 && currentCost > 0 {
					pct := (savings / currentCost) * 100
					recs = append(recs, Recommendation{
						Tier:   1,
						RuleID: RuleLosslessUpgrade,
						Scope:  scope,
						Title:  fmt.Sprintf("Switch %s → %s (lossless upgrade)", g.key.model, spec.LosslessReplacement),
						Detail: fmt.Sprintf(
							"%d calls on %s cost %s vs %s on %s, saving %s (%.1f%%) with same-provider upgrade parity.",
							g.calls, g.key.model, fmtUSD(currentCost), fmtUSD(replCost), replID, fmtUSD(savings), pct,
						),
						EstSavingsUSD: ptrFloat(savings),
						EstSavingsPct: ptrFloat(pct),
					})
					emittedLosslessUpgrade = true
				} else if math.Abs(savings) <= 1e-9 && g.calls >= downgradeMinCalls {
					familyNote := ""
					if spec.ModelFamily != "" && spec.ModelFamily == replSpec.ModelFamily {
						familyNote = fmt.Sprintf(" in %s", spec.ModelFamily)
					}
					recs = append(recs, Recommendation{
						Tier:   1,
						RuleID: RuleLosslessUpgrade,
						Scope:  scope,
						Title:  fmt.Sprintf("Switch %s → %s (same-price upgrade)", g.key.model, spec.LosslessReplacement),
						Detail: fmt.Sprintf(
							"%d calls on %s cost the same (%s) on %s, a newer drop-in generation%s on the same provider with compatible capabilities.",
							g.calls, g.key.model, fmtUSD(currentCost), replID, familyNote,
						),
					})
					emittedLosslessUpgrade = true
				}
			}
		}

		// Rule: Tier 1 deprecated_model. When a compatible cheaper or same-price
		// lossless replacement was already emitted above, skip this duplicate prompt.
		if spec.Status == "deprecated" && g.calls >= downgradeMinCalls && !emittedLosslessUpgrade {
			destination := spec.LosslessReplacement
			if destination == "" {
				destination = "a supported replacement model"
			}
			when := ""
			if spec.DeprecatedDate != "" {
				when = " (deprecated at " + spec.DeprecatedDate + ")"
			}
			recs = append(recs, Recommendation{
				Tier:   1,
				RuleID: RuleDeprecatedModel,
				Scope:  scope,
				Title:  fmt.Sprintf("Migrate deprecated model %s", g.key.model),
				Detail: fmt.Sprintf("%s is marked deprecated%s. Migrate to %s and verify behavior before the provider removes access.", g.key.model, when, destination),
			})
		}

		// Rule: Tier 1 prompt_caching.
		if spec.SupportsPromptCaching && spec.CachedInputPer1M != nil && *spec.CachedInputPer1M < spec.InputPer1M {
			avgIn := float64(g.tokensIn) / float64(g.calls)
			hitRate := 0.0
			if g.tokensIn > 0 {
				hitRate = float64(g.effectiveCache) / float64(g.tokensIn)
			}
			minCacheMet := spec.MinCacheTokens == nil || avgIn >= float64(*spec.MinCacheTokens)
			if g.calls >= cachingMinCalls && avgIn >= cachingMinAvgTokensIn && minCacheMet && hitRate < cachingMaxHitRate {
				targetCached := cachingConservativePct * float64(g.tokensIn)
				shiftTokens := targetCached - float64(g.effectiveCache)
				if shiftTokens > 0 {
					savings := shiftTokens * (spec.InputPer1M - *spec.CachedInputPer1M) / 1_000_000.0
					if savings > 1e-9 {
						var pctPtr *float64
						if currentCost > 0 {
							pctPtr = ptrFloat((savings / currentCost) * 100)
						}
						recs = append(recs, Recommendation{
							Tier:   1,
							RuleID: RulePromptCaching,
							Scope:  scope,
							Title:  fmt.Sprintf("Enable prompt caching for %s", scope),
							Detail: fmt.Sprintf(
								"%d calls averaging %.0f input tokens with only %.1f%% cache hit rate. Assuming 50%% of prompt prefix is cacheable (conservative estimate), caching saves ~%s.",
								g.calls, avgIn, hitRate*100, fmtUSD(savings),
							),
							EstSavingsUSD: ptrFloat(savings),
							EstSavingsPct: pctPtr,
						})
					}
				}
			}
		}

		// Rule: Tier 1 cache_write_overhead. Quantify write premiums net of
		// observed cache-read savings for this (feature, provider, model) group.
		if spec.CacheWritePer1M != nil && spec.CachedInputPer1M != nil &&
			g.effCacheWrite > 0 && g.calls >= cacheWriteOverheadMinCalls {
			readSavings := float64(g.effCached) / 1_000_000 * (spec.InputPer1M - *spec.CachedInputPer1M)
			writePremium := float64(g.effCacheWrite) / 1_000_000 * (*spec.CacheWritePer1M - spec.InputPer1M)
			netOverhead := writePremium - readSavings
			if netOverhead >= cacheWriteOverheadMinUSD {
				pct := 0.0
				if currentCost > 0 {
					pct = netOverhead / currentCost * 100
				}
				recs = append(recs, Recommendation{
					Tier:   1,
					RuleID: RuleCacheWriteOverhead,
					Scope:  scope,
					Title:  fmt.Sprintf("Review prompt-cache writes for %s", scope),
					Detail: fmt.Sprintf("Across %d calls, cache writes added %s in premiums while cache reads saved %s, for an estimated net cache overhead of %s. Check whether timestamps or user-specific values change the system prompt prefix and cause frequent rewrites; adjust the cache strategy or TTL.",
						g.calls, fmtUSD(writePremium), fmtUSD(readSavings), fmtUSD(netOverhead)),
					EstSavingsUSD: ptrFloat(netOverhead),
					EstSavingsPct: ptrFloat(pct),
				})
			}
		}

		// Rule: Tier 1 batch_api.
		if modelSupportsBatchAPI(spec) && spec.BatchDiscountPct != nil && *spec.BatchDiscountPct > 0 {
			streamRate := float64(g.streamCalls) / float64(g.calls)
			if g.calls >= batchMinCalls && streamRate < batchMaxStreamRate && currentCost >= batchMinCostUSD {
				pct := *spec.BatchDiscountPct
				savings := currentCost * (pct / 100.0)
				recs = append(recs, Recommendation{
					Tier:   1,
					RuleID: RuleBatchAPI,
					Scope:  scope,
					Title:  fmt.Sprintf("Consider Batch API for %s", scope),
					Detail: fmt.Sprintf(
						"%d calls (%.0f%% streaming, %s est. spend). If this workload is asynchronous / non-interactive, Batch API applies a %.0f%% discount (~%s savings).",
						g.calls, streamRate*100, fmtUSD(currentCost), pct, fmtUSD(savings),
					),
					EstSavingsUSD: ptrFloat(savings),
					EstSavingsPct: ptrFloat(pct),
				})
			}
		}

		// Rule: Tier 2 downgrade_candidate.
		if (spec.Tier == "flagship" || spec.Tier == "mid") && len(spec.DowngradeCandidates) > 0 {
			avgOut := float64(g.tokensOut) / float64(g.calls)
			if g.calls >= downgradeMinCalls && avgOut <= downgradeMaxAvgOut && currentCost > 0 {
				fallbackProfile := g.reasoningCalls == 0 && g.calls >= overthinkingFallbackMinCalls &&
					avgOut <= overthinkingFallbackMaxOut && (spec.Tier == "reasoning" || spec.Tier == "flagship")
				var (
					bestCand string
					bestCost float64
					found    bool
				)
				for _, cand := range spec.DowngradeCandidates {
					candSpec, candID, candOK := lookupCandidate(pack, cand, spec.Provider)
					if !candOK || !candidateCompatible(g, candSpec) {
						continue
					}
					c := groupCost(g, candSpec)
					if !found || c < bestCost || (c == bestCost && candID < bestCand) {
						bestCand = candID
						bestCost = c
						found = true
					}
				}
				if found {
					savings := currentCost - bestCost
					ratio := savings / currentCost
					if ratio >= downgradeMinSave {
						pct := ratio * 100
						recs = append(recs, Recommendation{
							Tier:   2,
							RuleID: RuleDowngradeCandidate,
							Scope:  scope,
							Title:  fmt.Sprintf("Candidate: downgrade %s → %s (verify quality first)", g.key.model, bestCand),
							Detail: fmt.Sprintf(
								"%d calls averaging %.0f output tokens on %s (%s). Switching to %s (%s) could save %s (%.1f%%); run a quality evaluation on your own samples before switching.",
								g.calls, avgOut, g.key.model, fmtUSD(currentCost), bestCand, fmtUSD(bestCost), fmtUSD(savings), pct,
							),
							EstSavingsUSD: ptrFloat(savings),
							EstSavingsPct: ptrFloat(pct),
						})
						if fallbackProfile {
							recs[len(recs)-1].Detail += " Short output profile; good candidate to evaluate a lower tier or lower reasoning effort. Verify accuracy on edge cases."
						}
					}
				}
			}
		}

		if spec.SupportsReasoning && len(spec.ReasoningEffortLevels) >= 2 && g.calls >= overthinkingMinCalls && g.reasoningCalls > 0 {
			avgReasoning := float64(g.tokensReasoning) / float64(g.reasoningCalls)
			avgVisibleOut := float64(g.tokensOutWithReasoning-g.tokensReasoning) / float64(g.reasoningCalls)
			if avgVisibleOut < 0 {
				avgVisibleOut = 0
			}
			shareDenominator := g.tokensOutWithReasoning
			if shareDenominator <= 0 {
				shareDenominator = g.tokensReasoning
			}
			reasoningShare := 0.0
			if shareDenominator > 0 {
				reasoningShare = float64(g.tokensReasoning) / float64(shareDenominator)
			}
			if avgVisibleOut <= overthinkingMaxVisibleOut && reasoningShare >= overthinkingMinShare {
				effortSummary := summarizeEfforts(g.reasoningEffortCounts)
				suggestion := lowerEffortSuggestion(spec.ReasoningEffortLevels, g.reasoningEffortCounts)
				recs = append(recs, Recommendation{
					Tier:   2,
					RuleID: RuleOverthinkingEffort,
					Scope:  scope,
					Title:  fmt.Sprintf("Evaluate lower reasoning effort for %s", scope),
					Detail: fmt.Sprintf("%s averages %.0f reasoning tokens for ~%.0f visible output tokens (%.0f%% reasoning overhead; effort observed: %s). %s Verify accuracy on edge cases before changing production settings.",
						g.key.feature, avgReasoning, avgVisibleOut, reasoningShare*100, effortSummary, suggestion),
				})
			}
		}

		if g.calls >= crossProviderMinCalls {
			if rec := a.crossProviderRecommendation(g, canonicalID, spec, currentCost); rec != nil {
				recs = append(recs, *rec)
			}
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

func (a *Accumulator) crossProviderRecommendation(g *groupStats, currentID string, currentSpec intel.ModelSpec, currentCost float64) *Recommendation {
	canonicalModel := currentSpec.CanonicalModel
	if canonicalModel == "" {
		canonicalModel = currentID
	}
	if currentCost <= 0 || canonicalModel == "" {
		return nil
	}
	if _, excluded := a.excludeProviders[normalizeProvider(g.provider)]; excluded {
		return nil
	}
	var best intel.IndexedModel
	var bestCost float64
	found := false
	for _, candidate := range a.pack.CandidatesByCanonical(canonicalModel) {
		provider := normalizeProvider(candidate.Spec.Provider)
		if provider == "" || provider == normalizeProvider(g.provider) {
			continue
		}
		if _, excluded := a.excludeProviders[provider]; excluded {
			continue
		}
		if a.stayInCloud && !isCloudProvider(provider) {
			continue
		}
		if candidate.Spec.Status == "deprecated" {
			continue
		}
		if !candidateCompatible(g, candidate.Spec) {
			continue
		}
		cost := groupCost(g, candidate.Spec)
		if !found || cost < bestCost || (cost == bestCost && candidate.ID < best.ID) {
			best, bestCost, found = candidate, cost, true
		}
	}
	if !found {
		return nil
	}
	savings := currentCost - bestCost
	savingsPct := savings / currentCost
	if savings+1e-9 < crossProviderMinSavingsUSD || savingsPct+1e-12 < crossProviderMinSavingsPct {
		return nil
	}
	return &Recommendation{
		Tier:   2,
		RuleID: RuleCrossProviderSwitch,
		Scope:  fmt.Sprintf("%s / %s", g.key.feature, g.key.model),
		Title:  fmt.Sprintf("Consider moving %s from %s to %s", g.key.model, g.provider, best.Spec.Provider),
		Detail: fmt.Sprintf("%d calls on %s/%s are estimated at %s. Hosting the same canonical model (%s) with %s is estimated at %s, saving %s (%.1f%%). Same canonical model weights; verify quantization, latency, compliance, and cloud commit constraints before switching.",
			g.calls, g.provider, g.key.model, fmtUSD(currentCost), canonicalModel, best.Spec.Provider, fmtUSD(bestCost), fmtUSD(savings), savingsPct*100),
		EstSavingsUSD: ptrFloat(savings),
		EstSavingsPct: ptrFloat(savingsPct * 100),
	}
}

func normalizeProvider(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider))
}

func modelSupportsBatchAPI(spec intel.ModelSpec) bool {
	if !spec.SupportsBatch {
		return false
	}
	if len(spec.SupportedAPIs) == 0 {
		return true
	}
	for _, api := range spec.SupportedAPIs {
		if strings.EqualFold(strings.TrimSpace(api), "batch") {
			return true
		}
	}
	return false
}

func isCloudProvider(provider string) bool {
	switch normalizeProvider(provider) {
	case "bedrock", "vertex", "azure":
		return true
	default:
		return false
	}
}

func groupCost(g *groupStats, spec intel.ModelSpec) float64 {
	baseCost := intel.EstimateCostForSpecBaseDetailed(
		spec,
		g.uncachedIn+g.effCached+g.effCacheWrite,
		g.tokensOut,
		g.effCached,
		g.effCacheWrite,
	)
	if spec.LongContextThresholdTokens == nil {
		return baseCost
	}
	usage, ok := g.longContextUsage[*spec.LongContextThresholdTokens]
	if !ok {
		return baseCost
	}
	longRates, ok := intel.LongContextPricingRatesForSpec(spec)
	if !ok {
		return baseCost
	}
	baseTierCost := intel.EstimateCostForSpecBaseDetailed(spec, usage.tokensIn, usage.tokensOut, usage.tokensCached, usage.tokensCacheWrite)
	longTierCost := intel.EstimateCostWithRates(longRates, usage.tokensIn, usage.tokensOut, usage.tokensCached, usage.tokensCacheWrite)
	return baseCost - baseTierCost + longTierCost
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

func isErrorEvent(ev event.Event) bool {
	if ev.OutcomeStatus != nil && *ev.OutcomeStatus != "success" {
		return true
	}
	return ev.StatusCode != nil && *ev.StatusCode >= 400
}

func hasPositiveToken(value *int64) bool {
	return value != nil && *value > 0
}

func lookupCandidate(pack *intel.Pack, modelID, provider string) (intel.ModelSpec, string, bool) {
	if canonicalID, spec, ok := pack.LookupByProvider(provider, modelID); ok {
		return spec, canonicalID, true
	}
	if canonicalID, spec, ok := pack.LookupCanonical(modelID); ok {
		return spec, canonicalID, true
	}
	return intel.ModelSpec{}, "", false
}

func candidateCompatible(g *groupStats, candidate intel.ModelSpec) bool {
	if candidate.MaxContextTokens != nil && g.maxTokensIn > *candidate.MaxContextTokens {
		return false
	}
	if g.usesTools && !candidate.SupportsToolCalling {
		return false
	}
	if g.usesStructuredOutput && !candidate.SupportsStructuredOutputs {
		return false
	}
	return true
}

func summarizeEfforts(counts map[string]int64) string {
	if len(counts) == 0 {
		return "not reported"
	}
	levels := make([]string, 0, len(counts))
	for level := range counts {
		levels = append(levels, level)
	}
	sort.Strings(levels)
	parts := make([]string, 0, len(levels))
	for _, level := range levels {
		parts = append(parts, fmt.Sprintf("%s (%d)", level, counts[level]))
	}
	return strings.Join(parts, ", ")
}

func lowerEffortSuggestion(levels []string, observed map[string]int64) string {
	standardOrder := map[string]int{"none": 0, "minimal": 1, "low": 2, "medium": 3, "high": 4, "xhigh": 5}
	observedLevels := make([]string, 0, len(observed))
	for level := range observed {
		observedLevels = append(observedLevels, level)
	}
	sort.Strings(observedLevels)
	for _, used := range observedLevels {
		index := -1
		for i, level := range levels {
			if strings.EqualFold(level, used) {
				index = i
				break
			}
		}
		if index > 0 {
			return fmt.Sprintf("Try lowering reasoning_effort on the same model (e.g. %s → %s) before switching models.", levels[index], levels[index-1])
		}
		if order, known := standardOrder[used]; known {
			lower := ""
			for _, level := range levels {
				if candidateOrder, isStandard := standardOrder[strings.ToLower(level)]; isStandard && candidateOrder < order && (lower == "" || candidateOrder > standardOrder[strings.ToLower(lower)]) {
					lower = level
				}
			}
			if lower != "" {
				return fmt.Sprintf("Try lowering reasoning_effort on the same model (e.g. %s → %s) before switching models.", used, lower)
			}
		}
	}
	return "Try lowering reasoning_effort on the same model before switching models."
}

func ptrFloat(v float64) *float64 {
	return &v
}

func fmtUSD(v float64) string {
	if v > 0 && v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}
