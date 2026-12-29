package recommend

import "fmt"

const (
	cachingMinCalls        = 10
	cachingMinAvgTokensIn  = 1000.0
	cachingMaxHitRate      = 0.20
	cachingConservativePct = 0.50
)

// evalASH103 evaluates prompt_caching (Tier 1).
func evalASH103(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	if !spec.SupportsPromptCaching || spec.CachedInputPer1M == nil || *spec.CachedInputPer1M >= spec.InputPer1M {
		return nil
	}
	avgIn := float64(ctx.g.tokensIn) / float64(ctx.g.calls)
	hitRate := 0.0
	if ctx.g.tokensIn > 0 {
		hitRate = float64(ctx.g.effectiveCache) / float64(ctx.g.tokensIn)
	}
	minCacheMet := spec.MinCacheTokens == nil || avgIn >= float64(*spec.MinCacheTokens)
	if ctx.g.calls < cachingMinCalls || avgIn < cachingMinAvgTokensIn || !minCacheMet || hitRate >= cachingMaxHitRate {
		return nil
	}
	targetCached := cachingConservativePct * float64(ctx.g.tokensIn)
	shiftTokens := targetCached - float64(ctx.g.effectiveCache)
	if shiftTokens <= 0 {
		return nil
	}
	savings := shiftTokens * (spec.InputPer1M - *spec.CachedInputPer1M) / 1_000_000.0
	if savings <= 1e-9 {
		return nil
	}
	var pctPtr *float64
	if ctx.currentCost > 0 {
		pctPtr = ptrFloat((savings / ctx.currentCost) * 100)
	}
	return &Recommendation{
		Scope: ctx.scope,
		Title: fmt.Sprintf("Enable prompt caching for %s", ctx.scope),
		Detail: fmt.Sprintf(
			"%d calls averaging %.0f input tokens with only %.1f%% cache hit rate. Assuming 50%% of prompt prefix is cacheable (conservative estimate), caching saves ~%s.",
			ctx.g.calls, avgIn, hitRate*100, fmtUSD(savings),
		),
		EstSavingsUSD: ptrFloat(savings),
		EstSavingsPct: pctPtr,
	}
}
