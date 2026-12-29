package recommend

import "fmt"

const deprecatedModelMinCalls = 10

// evalASH102 evaluates deprecated_model (Tier 1). When a compatible cheaper or
// same-price lossless replacement was already emitted by ASH101, skip this
// duplicate prompt.
func evalASH102(ctx *evalContext) *Recommendation {
	if ctx.spec.Status != "deprecated" || ctx.g.calls < deprecatedModelMinCalls || ctx.emitted[RuleLosslessUpgrade] {
		return nil
	}
	destination := ctx.spec.LosslessReplacement
	if destination == "" {
		destination = "a supported replacement model"
	}
	when := ""
	if ctx.spec.DeprecatedDate != "" {
		when = " (deprecated at " + ctx.spec.DeprecatedDate + ")"
	}
	return &Recommendation{
		Scope:  ctx.scope,
		Title:  fmt.Sprintf("Migrate deprecated model %s", ctx.g.key.model),
		Detail: fmt.Sprintf("%s is marked deprecated%s. Migrate to %s and verify behavior before the provider removes access.", ctx.g.key.model, when, destination),
	}
}
