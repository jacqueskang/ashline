package recommend

import "fmt"

const (
	cacheWriteOverheadMinCalls = 10
	cacheWriteOverheadMinUSD   = 1.0
)

// evalASH104 evaluates cache_write_overhead (Tier 1), quantifying write
// premiums net of observed cache-read savings for this attribution, provider, and model group.
func evalASH104(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	if spec.CacheWritePer1M == nil || spec.CachedInputPer1M == nil ||
		ctx.g.effCacheWrite <= 0 || ctx.g.calls < cacheWriteOverheadMinCalls {
		return nil
	}
	readSavings := float64(ctx.g.effCached) / 1_000_000 * (spec.InputPer1M - *spec.CachedInputPer1M)
	writePremium := float64(ctx.g.effCacheWrite) / 1_000_000 * (*spec.CacheWritePer1M - spec.InputPer1M)
	netOverhead := writePremium - readSavings
	if netOverhead < cacheWriteOverheadMinUSD {
		return nil
	}
	pct := 0.0
	if ctx.currentCost > 0 {
		pct = netOverhead / ctx.currentCost * 100
	}
	return &Recommendation{
		Scope: ctx.scope,
		Title: fmt.Sprintf("Review prompt-cache writes for %s", ctx.scope),
		Detail: fmt.Sprintf("Across %d calls, cache writes added %s in premiums while cache reads saved %s, for an estimated net cache overhead of %s. Check whether timestamps or user-specific values change the system prompt prefix and cause frequent rewrites; adjust the cache strategy or TTL.",
			ctx.g.calls, fmtUSD(writePremium), fmtUSD(readSavings), fmtUSD(netOverhead)),
		EstSavingsUSD: ptrFloat(netOverhead),
		EstSavingsPct: ptrFloat(pct),
	}
}
