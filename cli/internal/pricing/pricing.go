// Package pricing provides USD token pricing lookups and cost estimation.
//
// NOTE: The table below is a Phase 1 static fallback price table covering
// common models until the pull-only model intelligence pack is implemented.
package pricing

// ModelPrice holds USD prices per 1,000,000 tokens.
type ModelPrice struct {
	InputPer1M       float64
	CachedInputPer1M float64
	OutputPer1M      float64
}

// StaticFallbackPrices maps model IDs to Phase 1 static fallback USD rates
// per 1M tokens. Used only until pull-only model intelligence bundles land.
var StaticFallbackPrices = map[string]ModelPrice{
	"gpt-4.1":           {InputPer1M: 2.00, CachedInputPer1M: 0.50, OutputPer1M: 8.00},
	"gpt-4.1-mini":      {InputPer1M: 0.40, CachedInputPer1M: 0.10, OutputPer1M: 1.60},
	"gpt-4.1-nano":      {InputPer1M: 0.10, CachedInputPer1M: 0.025, OutputPer1M: 0.40},
	"gpt-4o":            {InputPer1M: 2.50, CachedInputPer1M: 1.25, OutputPer1M: 10.00},
	"gpt-4o-mini":       {InputPer1M: 0.15, CachedInputPer1M: 0.075, OutputPer1M: 0.60},
	"o3-mini":           {InputPer1M: 1.10, CachedInputPer1M: 0.55, OutputPer1M: 4.40},
	"claude-sonnet-4-5": {InputPer1M: 3.00, CachedInputPer1M: 0.30, OutputPer1M: 15.00},
}

// EstimateCost calculates the estimated USD cost for a single call using the
// static fallback price table. If tokensCached exceeds tokensIn, it is clamped
// to tokensIn so uncached input tokens never go negative.
//
// When the model is absent from the table, priced is false and cost is 0.
func EstimateCost(model string, tokensIn, tokensOut, tokensCached int64) (cost float64, priced bool) {
	p, ok := StaticFallbackPrices[model]
	if !ok {
		return 0, false
	}

	if tokensCached < 0 {
		tokensCached = 0
	}
	if tokensCached > tokensIn {
		tokensCached = tokensIn
	}
	uncachedIn := tokensIn - tokensCached

	cost = (float64(uncachedIn)*p.InputPer1M +
		float64(tokensCached)*p.CachedInputPer1M +
		float64(tokensOut)*p.OutputPer1M) / 1_000_000.0
	return cost, true
}
