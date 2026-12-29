package recommend

import (
	"fmt"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

const (
	crossProviderMinCalls      = 10
	crossProviderMinSavingsUSD = 1.0
	crossProviderMinSavingsPct = 0.15
)

// evalASH203 evaluates cross_provider_switch (Tier 2).
func evalASH203(ctx *evalContext) *Recommendation {
	g := ctx.g
	if g.calls < crossProviderMinCalls {
		return nil
	}
	canonicalModel := ctx.spec.CanonicalModel
	if canonicalModel == "" {
		canonicalModel = ctx.canonicalID
	}
	if ctx.currentCost <= 0 || canonicalModel == "" {
		return nil
	}
	if _, excluded := ctx.excludeProviders[normalizeProvider(g.provider)]; excluded {
		return nil
	}
	var best intel.IndexedModel
	var bestCost float64
	found := false
	for _, candidate := range ctx.pack.CandidatesByCanonical(canonicalModel) {
		provider := normalizeProvider(candidate.Spec.Provider)
		if provider == "" || provider == normalizeProvider(g.provider) {
			continue
		}
		if _, excluded := ctx.excludeProviders[provider]; excluded {
			continue
		}
		if ctx.stayInCloud && !isCloudProvider(provider) {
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
	savings := ctx.currentCost - bestCost
	savingsPct := savings / ctx.currentCost
	if savings+1e-9 < crossProviderMinSavingsUSD || savingsPct+1e-12 < crossProviderMinSavingsPct {
		return nil
	}
	return &Recommendation{
		Scope: fmt.Sprintf("%s / %s", g.key.feature, g.key.model),
		Title: fmt.Sprintf("Consider moving %s from %s to %s", g.key.model, g.provider, best.Spec.Provider),
		Detail: fmt.Sprintf("%d calls on %s/%s are estimated at %s. Hosting the same canonical model (%s) with %s is estimated at %s, saving %s (%.1f%%). Same canonical model weights; verify quantization, latency, compliance, and cloud commit constraints before switching.",
			g.calls, g.provider, g.key.model, fmtUSD(ctx.currentCost), canonicalModel, best.Spec.Provider, fmtUSD(bestCost), fmtUSD(savings), savingsPct*100),
		EstSavingsUSD: ptrFloat(savings),
		EstSavingsPct: ptrFloat(savingsPct * 100),
	}
}
