package recommend

import (
	"fmt"
	"math"
)

const losslessSamePriceMinCalls = 10

// evalASH101 evaluates lossless_upgrade (Tier 1). It runs before ASH102 so
// deprecated models with a compatible cheaper or same-price replacement emit
// the actionable upgrade rule rather than a duplicate deprecation prompt.
func evalASH101(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	if spec.LosslessReplacement == "" || ctx.canonicalID == spec.LosslessReplacement {
		return nil
	}
	replSpec, replID, replOK := lookupCandidate(ctx.pack, spec.LosslessReplacement, spec.Provider)
	if !replOK || !candidateCompatible(ctx.g, spec, replSpec) {
		return nil
	}
	replCost := groupCost(ctx.g, replSpec)
	savings := ctx.currentCost - replCost
	if savings > 1e-9 && ctx.currentCost > 0 {
		pct := (savings / ctx.currentCost) * 100
		return &Recommendation{
			Scope: ctx.scope,
			Title: fmt.Sprintf("Switch %s → %s (lossless upgrade)", ctx.g.key.model, spec.LosslessReplacement),
			Detail: fmt.Sprintf(
				"%d calls on %s cost %s vs %s on %s, saving %s (%.1f%%) with same-provider upgrade parity.",
				ctx.g.calls, ctx.g.key.model, fmtUSD(ctx.currentCost), fmtUSD(replCost), replID, fmtUSD(savings), pct,
			),
			EstSavingsUSD: ptrFloat(savings),
			EstSavingsPct: ptrFloat(pct),
		}
	}
	if math.Abs(savings) <= 1e-9 && ctx.g.calls >= losslessSamePriceMinCalls {
		familyNote := ""
		if spec.ModelFamily != "" && spec.ModelFamily == replSpec.ModelFamily {
			familyNote = fmt.Sprintf(" in %s", spec.ModelFamily)
		}
		return &Recommendation{
			Scope: ctx.scope,
			Title: fmt.Sprintf("Switch %s → %s (same-price upgrade)", ctx.g.key.model, spec.LosslessReplacement),
			Detail: fmt.Sprintf(
				"%d calls on %s cost the same (%s) on %s, a newer drop-in generation%s on the same provider with compatible capabilities.",
				ctx.g.calls, ctx.g.key.model, fmtUSD(ctx.currentCost), replID, familyNote,
			),
		}
	}
	return nil
}
