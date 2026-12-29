package recommend

import "fmt"

const (
	longContextCliffMinCalls      = 5
	longContextCliffMinSavingsUSD = 1.0
)

// evalASH106 evaluates long_context_tier_cliff (Tier 1), attributing the extra
// charge only to individual requests that crossed this model's strict threshold.
func evalASH106(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	if spec.LongContextThresholdTokens == nil || ctx.g.longContextCalls < longContextCliffMinCalls {
		return nil
	}
	savings := ctx.g.longContextActualUSD - ctx.g.longContextBaseUSD
	if savings < longContextCliffMinSavingsUSD {
		return nil
	}
	share := float64(ctx.g.longContextCalls) / float64(ctx.g.calls) * 100
	pct := 0.0
	if ctx.currentCost > 0 {
		pct = savings / ctx.currentCost * 100
	}
	return &Recommendation{
		Scope: fmt.Sprintf("%s / %s/%s", ctx.g.key.feature, ctx.g.provider, ctx.g.key.model),
		Title: fmt.Sprintf("Reduce long-context threshold crossings for %s/%s", ctx.g.provider, ctx.g.key.model),
		Detail: fmt.Sprintf("%s on %s/%s has %.1f%% (%d/%d) requests above the %d-token threshold, adding an estimated %s in long-context charges. Trim conversation history, use RAG chunking, or summarize context to keep requests below the threshold.",
			ctx.g.key.feature, ctx.g.provider, ctx.g.key.model, share, ctx.g.longContextCalls, ctx.g.calls, *spec.LongContextThresholdTokens, fmtUSD(savings)),
		EstSavingsUSD: ptrFloat(savings),
		EstSavingsPct: ptrFloat(pct),
	}
}
