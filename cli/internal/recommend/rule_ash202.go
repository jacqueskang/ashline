package recommend

import (
	"fmt"
	"sort"
	"strings"
)

const (
	overthinkingMinCalls      = 10
	overthinkingMaxVisibleOut = 150.0
	overthinkingMinShare      = 0.50
)

// evalASH202 evaluates overthinking_effort (Tier 2).
func evalASH202(ctx *evalContext) *Recommendation {
	spec := ctx.spec
	g := ctx.g
	if !spec.SupportsReasoning || len(spec.ReasoningEffortLevels) < 2 || g.calls < overthinkingMinCalls || g.reasoningCalls <= 0 {
		return nil
	}
	avgReasoning := float64(g.tokensReasoning) / float64(g.reasoningCalls)
	avgVisibleOut := float64(g.tokensOutWithReasoning-g.tokensReasoning) / float64(g.reasoningCalls)
	if avgVisibleOut < 0 {
		avgVisibleOut = 0
	}
	shareDenominator := g.tokensOutWithReasoning
	if shareDenominator <= 0 {
		shareDenominator = g.tokensReasoning
	}
	reasoningShare := 0.0
	if shareDenominator > 0 {
		reasoningShare = float64(g.tokensReasoning) / float64(shareDenominator)
	}
	if avgVisibleOut > overthinkingMaxVisibleOut || reasoningShare < overthinkingMinShare {
		return nil
	}
	effortSummary := summarizeEfforts(g.reasoningEffortCounts)
	suggestion := lowerEffortSuggestion(spec.ReasoningEffortLevels, g.reasoningEffortCounts)
	return &Recommendation{
		Scope: ctx.scope,
		Title: fmt.Sprintf("Evaluate lower reasoning effort for %s", ctx.scope),
		Detail: fmt.Sprintf("%s averages %.0f reasoning tokens for ~%.0f visible output tokens (%.0f%% reasoning overhead; effort observed: %s). %s Verify accuracy on edge cases before changing production settings.",
			g.key.feature, avgReasoning, avgVisibleOut, reasoningShare*100, effortSummary, suggestion),
	}
}

func summarizeEfforts(counts map[string]int64) string {
	if len(counts) == 0 {
		return "not reported"
	}
	levels := make([]string, 0, len(counts))
	for level := range counts {
		levels = append(levels, level)
	}
	sort.Strings(levels)
	parts := make([]string, 0, len(levels))
	for _, level := range levels {
		parts = append(parts, fmt.Sprintf("%s (%d)", level, counts[level]))
	}
	return strings.Join(parts, ", ")
}

func lowerEffortSuggestion(levels []string, observed map[string]int64) string {
	standardOrder := map[string]int{"none": 0, "minimal": 1, "low": 2, "medium": 3, "high": 4, "xhigh": 5}
	observedLevels := make([]string, 0, len(observed))
	for level := range observed {
		observedLevels = append(observedLevels, level)
	}
	sort.Strings(observedLevels)
	for _, used := range observedLevels {
		index := -1
		for i, level := range levels {
			if strings.EqualFold(level, used) {
				index = i
				break
			}
		}
		if index > 0 {
			return fmt.Sprintf("Try lowering reasoning_effort on the same model (e.g. %s → %s) before switching models.", levels[index], levels[index-1])
		}
		if order, known := standardOrder[used]; known {
			lower := ""
			for _, level := range levels {
				if candidateOrder, isStandard := standardOrder[strings.ToLower(level)]; isStandard && candidateOrder < order && (lower == "" || candidateOrder > standardOrder[strings.ToLower(lower)]) {
					lower = level
				}
			}
			if lower != "" {
				return fmt.Sprintf("Try lowering reasoning_effort on the same model (e.g. %s → %s) before switching models.", used, lower)
			}
		}
	}
	return "Try lowering reasoning_effort on the same model before switching models."
}
