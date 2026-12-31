package recommend

import (
	"maps"
	"strings"
)

// Merge folds all accumulated group statistics from other into a.
// Both accumulators should share the same pack and options.
func (a *Accumulator) Merge(other *Accumulator) {
	if other == nil || len(other.groups) == 0 {
		return
	}
	for k, src := range other.groups {
		dst, ok := a.groups[k]
		if !ok {
			cloned := *src
			if len(src.reasoningEffortCounts) > 0 {
				cloned.reasoningEffortCounts = maps.Clone(src.reasoningEffortCounts)
			}
			if len(src.longContextUsage) > 0 {
				cloned.longContextUsage = maps.Clone(src.longContextUsage)
			}
			a.groups[k] = &cloned
			continue
		}
		dst.calls += src.calls
		dst.tokensIn += src.tokensIn
		dst.tokensOut += src.tokensOut
		dst.effectiveCache += src.effectiveCache
		dst.uncachedIn += src.uncachedIn
		dst.effCached += src.effCached
		dst.effCacheWrite += src.effCacheWrite
		dst.totalRetries += src.totalRetries
		dst.errorCalls += src.errorCalls
		dst.errorCostUSD += src.errorCostUSD
		dst.pricedErrorCalls += src.pricedErrorCalls
		dst.streamCalls += src.streamCalls
		dst.streamUnknownCalls += src.streamUnknownCalls
		dst.tokensReasoning += src.tokensReasoning
		dst.tokensOutWithReasoning += src.tokensOutWithReasoning
		dst.reasoningCalls += src.reasoningCalls
		if src.maxTokensIn > dst.maxTokensIn {
			dst.maxTokensIn = src.maxTokensIn
		}
		dst.usesTools = dst.usesTools || src.usesTools
		dst.usesStructuredOutput = dst.usesStructuredOutput || src.usesStructuredOutput
		dst.toolUsageUnknown = dst.toolUsageUnknown || src.toolUsageUnknown
		dst.structuredUsageUnknown = dst.structuredUsageUnknown || src.structuredUsageUnknown
		dst.longContextCalls += src.longContextCalls
		dst.longContextActualUSD += src.longContextActualUSD
		dst.longContextBaseUSD += src.longContextBaseUSD
		if len(src.reasoningEffortCounts) > 0 {
			if dst.reasoningEffortCounts == nil {
				dst.reasoningEffortCounts = make(map[string]int64, len(src.reasoningEffortCounts))
			}
			for effort, count := range src.reasoningEffortCounts {
				dst.reasoningEffortCounts[effort] += count
			}
		}
		if len(src.longContextUsage) > 0 {
			if dst.longContextUsage == nil {
				dst.longContextUsage = make(map[int64]tierUsage, len(src.longContextUsage))
			}
			for threshold, usage := range src.longContextUsage {
				cur := dst.longContextUsage[threshold]
				cur.tokensIn += usage.tokensIn
				cur.tokensOut += usage.tokensOut
				cur.tokensCached += usage.tokensCached
				cur.tokensCacheWrite += usage.tokensCacheWrite
				dst.longContextUsage[threshold] = cur
			}
		}
	}
}

// TargetFromTitle extracts the target model ID from recommendation titles
// such as "Switch gpt-4o → gpt-5.1 (lossless upgrade)".
func TargetFromTitle(title string) string {
	_, rest, ok := strings.Cut(title, " → ")
	if !ok {
		return ""
	}
	if before, _, hasParen := strings.Cut(rest, " ("); hasParen {
		rest = before
	}
	return strings.TrimSpace(rest)
}
