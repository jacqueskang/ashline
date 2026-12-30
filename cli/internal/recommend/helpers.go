package recommend

import (
	"fmt"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func normalizeProvider(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider))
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

func candidateCompatible(g *groupStats, source, candidate intel.ModelSpec) bool {
	if candidate.MaxContextTokens != nil && g.maxTokensIn > *candidate.MaxContextTokens {
		return false
	}
	// Preserve known source capabilities when the workload does not say
	// whether it relies on them.
	if (g.usesTools || g.toolUsageUnknown && source.SupportsToolCalling) && !candidate.SupportsToolCalling {
		return false
	}
	if (g.usesStructuredOutput || g.structuredUsageUnknown && source.SupportsStructuredOutputs) && !candidate.SupportsStructuredOutputs {
		return false
	}
	return true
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
