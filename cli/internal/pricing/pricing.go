// Package pricing provides USD token pricing lookups and cost estimation,
// delegating to the versioned Ashline model intelligence pack (internal/intel).
package pricing

import "github.com/jacqueskang/ashline/cli/internal/intel"

// ModelPrice holds USD prices per 1,000,000 tokens.
type ModelPrice struct {
	InputPer1M       float64
	CachedInputPer1M float64
	CacheWritePer1M  float64
	OutputPer1M      float64
}

// StaticFallbackPrices exposes the embedded intelligence pack rates as a map
// for backward-compatible inspection. Source of truth is internal/intel.
var StaticFallbackPrices = buildFallbackMap(intel.Embedded())

func buildFallbackMap(pack *intel.Pack) map[string]ModelPrice {
	out := make(map[string]ModelPrice, len(pack.Models))
	for model, spec := range pack.Models {
		cached := spec.InputPer1M
		if spec.CachedInputPer1M != nil {
			cached = *spec.CachedInputPer1M
		}
		cacheWrite := spec.InputPer1M
		if spec.CacheWritePer1M != nil {
			cacheWrite = *spec.CacheWritePer1M
		}
		out[model] = ModelPrice{
			InputPer1M:       spec.InputPer1M,
			CachedInputPer1M: cached,
			CacheWritePer1M:  cacheWrite,
			OutputPer1M:      spec.OutputPer1M,
		}
	}
	return out
}

// EstimateCost calculates the estimated USD cost for a single call using the
// embedded intelligence pack. When the model is absent, priced is false and
// cost is 0.
func EstimateCost(model string, tokensIn, tokensOut, tokensCached int64) (cost float64, priced bool) {
	return EstimateCostWithPackDetailed(intel.Embedded(), model, tokensIn, tokensOut, tokensCached, 0)
}

// EstimateCostWithPack calculates the estimated USD cost for a single call
// using the supplied intelligence pack (falling back to embedded if nil).
func EstimateCostWithPack(pack *intel.Pack, model string, tokensIn, tokensOut, tokensCached int64) (cost float64, priced bool) {
	return EstimateCostWithPackDetailed(pack, model, tokensIn, tokensOut, tokensCached, 0)
}

// EstimateCostWithPackDetailed calculates the estimated USD cost for a single
// call including prompt cache write tokens using the supplied intelligence pack
// (falling back to embedded if nil).
func EstimateCostWithPackDetailed(pack *intel.Pack, model string, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) (cost float64, priced bool) {
	if pack == nil {
		pack = intel.Embedded()
	}
	return pack.EstimateCostDetailed(model, tokensIn, tokensOut, tokensCached, tokensCacheWrite)
}

// EstimateCostByProviderWithPackDetailed uses provider-specific pricing when
// the pack has an exact provider/model entry, then falls back to model lookup.
func EstimateCostByProviderWithPackDetailed(pack *intel.Pack, provider, model string, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) (cost float64, priced bool) {
	if pack == nil {
		pack = intel.Embedded()
	}
	return pack.EstimateCostByProviderDetailed(provider, model, tokensIn, tokensOut, tokensCached, tokensCacheWrite)
}
