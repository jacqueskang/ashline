package recommend

import "fmt"

const (
	downgradeMinCalls            = 10
	downgradeMaxAvgOut           = 300.0
	downgradeMinSave             = 0.30
	overthinkingFallbackMinCalls = 20
	overthinkingFallbackMaxOut   = 80.0
)

// evalASH201 evaluates downgrade_candidate (Tier 2).
func evalASH201(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	if (spec.Tier != "flagship" && spec.Tier != "mid") || len(spec.DowngradeCandidates) == 0 {
		return nil
	}
	avgOut := float64(ctx.g.tokensOut) / float64(ctx.g.calls)
	if ctx.g.calls < downgradeMinCalls || avgOut > downgradeMaxAvgOut || ctx.currentCost <= 0 {
		return nil
	}
	fallbackProfile := ctx.g.reasoningCalls == 0 && ctx.g.calls >= overthinkingFallbackMinCalls &&
		avgOut <= overthinkingFallbackMaxOut && (spec.Tier == "reasoning" || spec.Tier == "flagship")
	var (
		bestCand   string
		bestCost   float64
		bestActive bool
		found      bool
	)
	for _, cand := range spec.DowngradeCandidates {
		candSpec, candID, candOK := lookupCandidate(ctx.pack, cand, spec.Provider)
		if !candOK || !candidateCompatible(ctx.g, candSpec) {
			continue
		}
		candActive := candSpec.Status != "deprecated"
		if found && bestActive && !candActive {
			continue
		}
		c := groupCost(ctx.g, candSpec)
		if !found || (candActive && !bestActive) || c < bestCost || (c == bestCost && candID < bestCand) {
			bestCand = candID
			bestCost = c
			bestActive = candActive
			found = true
		}
	}
	if !found {
		return nil
	}
	savings := ctx.currentCost - bestCost
	ratio := savings / ctx.currentCost
	if ratio < downgradeMinSave {
		return nil
	}
	pct := ratio * 100
	detail := fmt.Sprintf(
		"%d calls averaging %.0f output tokens on %s (%s). Switching to %s (%s) could save %s (%.1f%%); run a quality evaluation on your own samples before switching.",
		ctx.g.calls, avgOut, ctx.g.key.model, fmtUSD(ctx.currentCost), bestCand, fmtUSD(bestCost), fmtUSD(savings), pct,
	)
	if fallbackProfile {
		detail += " Short output profile; good candidate to evaluate a lower tier or lower reasoning effort. Verify accuracy on edge cases."
	}
	return &Recommendation{
		Scope:         ctx.scope,
		Title:         fmt.Sprintf("Candidate: downgrade %s → %s (verify quality first)", ctx.g.key.model, bestCand),
		Detail:        detail,
		EstSavingsUSD: ptrFloat(savings),
		EstSavingsPct: ptrFloat(pct),
	}
}
