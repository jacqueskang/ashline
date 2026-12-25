// Package recommend evaluates deterministic, zero-token optimization rules
// (Tier 1 zero-quality-risk wins and Tier 2 high-ROI downgrade candidates)
// against Ashline usage events and a model intelligence pack.
package recommend

import (
	"fmt"
	"sort"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

const (
	unattributedFeature = "(unattributed)"

	RuleLosslessUpgrade    = "lossless_upgrade"
	RulePromptCaching      = "prompt_caching"
	RuleRetryErrorWaste    = "retry_error_waste"
	RuleBatchAPI           = "batch_api"
	RuleDowngradeCandidate = "downgrade_candidate"

	// Rule thresholds.
	cachingMinCalls        = 10
	cachingMinAvgTokensIn  = 1000.0
	cachingMaxHitRate      = 0.20
	cachingConservativePct = 0.50

	retryWasteMinFailures   = 3
	retryWasteMinFailRate   = 0.05
	retryWasteMinRetryCount = 5

	batchMinCalls      = 50
	batchMinNonStream  = 0.90
	batchMinCostUSD    = 0.10
	downgradeMinCalls  = 10
	downgradeMaxAvgOut = 300.0
	downgradeMinSave   = 0.30
)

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
	feature string
	model   string
}

type groupStats struct {
	key            groupKey
	calls          int64
	tokensIn       int64
	tokensOut      int64
	effectiveCache int64
	uncachedIn     int64
	effCached      int64
	effCacheWrite  int64
	errors         int64
	timeouts       int64
	retries        int64
	nonStreamCalls int64
}

// Accumulator incrementally collects per-(feature, model) statistics in O(groups)
// memory and evaluates deterministic Tier 1 / Tier 2 recommendations on Build.
type Accumulator struct {
	pack   *intel.Pack
	groups map[groupKey]*groupStats
}

// NewAccumulator creates a streaming recommendation accumulator.
func NewAccumulator(pack *intel.Pack) *Accumulator {
	if pack == nil {
		pack = intel.Embedded()
	}
	return &Accumulator{
		pack:   pack,
		groups: make(map[groupKey]*groupStats),
	}
}

// Add folds a single event into the accumulator without retaining the event slice.
func (a *Accumulator) Add(ev event.Event) {
	feature := unattributedFeature
	if ev.Feature != nil && *ev.Feature != "" {
		feature = *ev.Feature
	}
	k := groupKey{feature: feature, model: ev.Model}
	g, ok := a.groups[k]
	if !ok {
		g = &groupStats{key: k}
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

	if ev.OutcomeStatus != nil {
		switch *ev.OutcomeStatus {
		case "error":
			g.errors++
		case "timeout":
			g.timeouts++
		}
	}
	if ev.RetryCount != nil {
		g.retries += *ev.RetryCount
	}
	if ev.IsStream != nil && !*ev.IsStream {
		g.nonStreamCalls++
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

		// Rule: Tier 1 retry_error_waste (does not require model pricing).
		failures := g.errors + g.timeouts
		failRate := float64(failures) / float64(g.calls)
		if (failures >= retryWasteMinFailures && failRate >= retryWasteMinFailRate) || g.retries >= retryWasteMinRetryCount {
			recs = append(recs, Recommendation{
				Tier:   1,
				RuleID: RuleRetryErrorWaste,
				Scope:  scope,
				Title:  fmt.Sprintf("Investigate failures & retries on %s", scope),
				Detail: fmt.Sprintf(
					"%d errors, %d timeouts (%.1f%% failure rate), and %d total retries across %d calls; fixing transient errors eliminates wasted spend with zero quality risk.",
					g.errors, g.timeouts, failRate*100, g.retries, g.calls,
				),
			})
		}

		canonicalID, spec, ok := pack.LookupCanonical(g.key.model)
		if !ok {
			continue
		}

		currentCost := groupCost(g, spec)

		// Rule: Tier 1 lossless_upgrade.
		if spec.LosslessReplacement != "" && canonicalID != spec.LosslessReplacement {
			if replSpec, replOK := pack.Lookup(spec.LosslessReplacement); replOK {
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
							g.calls, g.key.model, fmtUSD(currentCost), fmtUSD(replCost), spec.LosslessReplacement, fmtUSD(savings), pct,
						),
						EstSavingsUSD: ptrFloat(savings),
						EstSavingsPct: ptrFloat(pct),
					})
				}
			}
		}

		// Rule: Tier 1 prompt_caching.
		if spec.SupportsPromptCaching && spec.CachedInputPer1M != nil && *spec.CachedInputPer1M < spec.InputPer1M {
			avgIn := float64(g.tokensIn) / float64(g.calls)
			hitRate := 0.0
			if g.tokensIn > 0 {
				hitRate = float64(g.effectiveCache) / float64(g.tokensIn)
			}
			if g.calls >= cachingMinCalls && avgIn >= cachingMinAvgTokensIn && hitRate < cachingMaxHitRate {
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

		// Rule: Tier 1 batch_api.
		if spec.SupportsBatch && spec.BatchDiscountPct != nil && *spec.BatchDiscountPct > 0 {
			nonStreamRate := float64(g.nonStreamCalls) / float64(g.calls)
			if g.calls >= batchMinCalls && nonStreamRate >= batchMinNonStream && currentCost >= batchMinCostUSD {
				pct := *spec.BatchDiscountPct
				savings := currentCost * (pct / 100.0)
				recs = append(recs, Recommendation{
					Tier:   1,
					RuleID: RuleBatchAPI,
					Scope:  scope,
					Title:  fmt.Sprintf("Consider Batch API for %s", scope),
					Detail: fmt.Sprintf(
						"%d calls (%.0f%% non-streaming, %s est. spend). If this workload is asynchronous / non-interactive, Batch API applies a %.0f%% discount (~%s savings).",
						g.calls, nonStreamRate*100, fmtUSD(currentCost), pct, fmtUSD(savings),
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
				var (
					bestCand string
					bestCost float64
					found    bool
				)
				for _, cand := range spec.DowngradeCandidates {
					candSpec, candOK := pack.Lookup(cand)
					if !candOK {
						continue
					}
					c := groupCost(g, candSpec)
					if !found || c < bestCost || (c == bestCost && cand < bestCand) {
						bestCand = cand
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
					}
				}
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

func groupCost(g *groupStats, spec intel.ModelSpec) float64 {
	return intel.EstimateCostForSpecDetailed(
		spec,
		g.uncachedIn+g.effCached+g.effCacheWrite,
		g.tokensOut,
		g.effCached,
		g.effCacheWrite,
	)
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
