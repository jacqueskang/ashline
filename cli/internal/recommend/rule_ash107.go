package recommend

import "fmt"

const (
	excessiveRetriesMinCalls      = 10
	excessiveRetriesMinRetryCount = 5
	excessiveRetriesMinRetryRate  = 0.15
	excessiveRetriesMinErrorCalls = 5
	excessiveRetriesMinErrorRate  = 0.05
)

// evalASH107 evaluates excessive_retries (Tier 1). Triggering depends on
// observed call ratios; cost is shown only for failed calls with priced token usage.
func evalASH107(ctx *evalContext) *Recommendation {
	g := ctx.g
	errorRate := float64(g.errorCalls) / float64(g.calls)
	retryRate := float64(g.totalRetries) / float64(g.calls)
	highRetryRate := g.totalRetries >= excessiveRetriesMinRetryCount && retryRate >= excessiveRetriesMinRetryRate
	highErrorRate := g.errorCalls >= excessiveRetriesMinErrorCalls && errorRate >= excessiveRetriesMinErrorRate
	if g.calls < excessiveRetriesMinCalls || (!highRetryRate && !highErrorRate) {
		return nil
	}
	detail := fmt.Sprintf("%d failed calls (%.1f%%) and %d retries (%.1f%% retries per call) across %d calls",
		g.errorCalls, errorRate*100, g.totalRetries, retryRate*100, g.calls)
	if g.pricedErrorCalls > 0 {
		detail += fmt.Sprintf("; token-priced failed calls (%d) cost an estimated %s", g.pricedErrorCalls, fmtUSD(g.errorCostUSD))
		if g.pricedErrorCalls < g.errorCalls {
			detail += fmt.Sprintf("; %d other failed calls without priced token counts are excluded", g.errorCalls-g.pricedErrorCalls)
		}
	} else if g.errorCalls == 0 {
		detail += "; no failed calls were observed, so no error-call cost estimate is available"
	} else {
		detail += "; failed calls had no priced token counts, so no error-call cost estimate is available"
	}
	detail += "; check 429 backoff, timeout settings, and model capacity"
	return &Recommendation{
		Scope:  ctx.scope,
		Title:  fmt.Sprintf("Investigate excessive retries or failures on %s", ctx.scope),
		Detail: detail,
	}
}
