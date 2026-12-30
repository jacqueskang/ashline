package recommend

import "fmt"

const (
	downgradeMinCalls            = 10
	downgradeMaxAvgOut           = 300.0
	downgradeMinSave             = 0.30
	overthinkingFallbackMinCalls = 20
	overthinkingFallbackMaxOut   = 80.0
)

func downgradeTierRank(tier string) int {
	switch tier {
	case "flagship", "reasoning":
		return 3
	case "mid":
		return 2
	case "mini":
		return 1
	case "nano":
		return 0
	default:
		return -1
	}
}

// evalASH201 evaluates downgrade_candidate (Tier 2).
// It always recommends a single-tier step-down (preferring mid over mini/nano,
// and mini over nano) and applies the 300-token short-output gate only when
// stepping down to mini/nano, using visible output tokens (excluding reasoning).
func evalASH201(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	if (spec.Tier != "flagship" && spec.Tier != "reasoning" && spec.Tier != "mid") || len(spec.DowngradeCandidates) == 0 {
		return nil
	}
	if ctx.g.calls < downgradeMinCalls || ctx.currentCost <= 0 {
		return nil
	}
	avgOut := float64(ctx.g.tokensOut) / float64(ctx.g.calls)
	visibleOut := ctx.g.tokensOut - ctx.g.tokensReasoning
	if visibleOut < 0 {
		visibleOut = 0
	}
	visibleAvgOut := float64(visibleOut) / float64(ctx.g.calls)
	fallbackProfile := ctx.g.reasoningCalls == 0 && ctx.g.calls >= overthinkingFallbackMinCalls &&
		visibleAvgOut <= overthinkingFallbackMaxOut && spec.Tier == "flagship"
	var (
		bestCand   string
		bestCost   float64
		bestRank   int
		bestActive bool
		found      bool
	)
	for _, cand := range spec.DowngradeCandidates {
		candSpec, candID, candOK := lookupCandidate(ctx.pack, cand, spec.Provider)
		if !candOK || !candidateCompatible(ctx.g, candSpec) {
			continue
		}
		if candSpec.Tier != "mid" && visibleAvgOut > downgradeMaxAvgOut {
			continue
		}
		c := groupCost(ctx.g, candSpec)
		if (ctx.currentCost-c)/ctx.currentCost < downgradeMinSave {
			continue
		}
		candActive := candSpec.Status != "deprecated"
		candRank := downgradeTierRank(candSpec.Tier)
		if found && bestActive && !candActive {
			continue
		}
		better := !found ||
			(candActive && !bestActive) ||
			(candActive == bestActive && candRank > bestRank) ||
			(candActive == bestActive && candRank == bestRank && c < bestCost) ||
			(candActive == bestActive && candRank == bestRank && c == bestCost && candID < bestCand)
		if better {
			bestCand = candID
			bestCost = c
			bestRank = candRank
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
