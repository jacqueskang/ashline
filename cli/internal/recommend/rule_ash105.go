package recommend

import (
	"fmt"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

const (
	batchMinCalls      = 50
	batchMaxStreamRate = 0.50
	batchMinCostUSD    = 0.10
)

// evalASH105 evaluates batch_api (Tier 1).
func evalASH105(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	if !modelSupportsBatchAPI(spec) || spec.BatchDiscountPct == nil || *spec.BatchDiscountPct <= 0 {
		return nil
	}
	streamRate := float64(ctx.g.streamCalls) / float64(ctx.g.calls)
	if ctx.g.calls < batchMinCalls || streamRate >= batchMaxStreamRate || ctx.currentCost < batchMinCostUSD {
		return nil
	}
	pct := *spec.BatchDiscountPct
	savings := ctx.currentCost * (pct / 100.0)
	return &Recommendation{
		Scope: ctx.scope,
		Title: fmt.Sprintf("Consider Batch API for %s", ctx.scope),
		Detail: fmt.Sprintf(
			"%d calls (%.0f%% streaming, %s est. spend). If this workload is asynchronous / non-interactive, Batch API applies a %.0f%% discount (~%s savings).",
			ctx.g.calls, streamRate*100, fmtUSD(ctx.currentCost), pct, fmtUSD(savings),
		),
		EstSavingsUSD: ptrFloat(savings),
		EstSavingsPct: ptrFloat(pct),
	}
}

func modelSupportsBatchAPI(spec intel.ModelSpec) bool {
	if !spec.SupportsBatch {
		return false
	}
	if len(spec.SupportedAPIs) == 0 {
		return true
	}
	for _, api := range spec.SupportedAPIs {
		if strings.EqualFold(strings.TrimSpace(api), "batch") {
			return true
		}
	}
	return false
}
