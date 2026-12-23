package main

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

func checkDualSourceDiff(id string, mdIn, llIn, mdOut, llOut, maxDiff float64) []string {
	var anoms []string
	if diff := symRelDiffPct(mdIn, llIn); diff > maxDiff {
		anoms = append(anoms, fmt.Sprintf(
			"`%s`: dual-source input_per_1m mismatch %.2f%% > %.2f%% (models.dev=$%g vs litellm=$%g)",
			id, diff, maxDiff, mdIn, llIn,
		))
	}
	if diff := symRelDiffPct(mdOut, llOut); diff > maxDiff {
		anoms = append(anoms, fmt.Sprintf(
			"`%s`: dual-source output_per_1m mismatch %.2f%% > %.2f%% (models.dev=$%g vs litellm=$%g)",
			id, diff, maxDiff, mdOut, llOut,
		))
	}
	return anoms
}

func checkPriceSanity(id string, spec outputModelSpec) []string {
	var anoms []string
	if spec.InputPer1M <= 0 {
		anoms = append(anoms, fmt.Sprintf("`%s`: input_per_1m must be > 0 (got %g)", id, spec.InputPer1M))
	}
	if spec.OutputPer1M <= 0 {
		anoms = append(anoms, fmt.Sprintf("`%s`: output_per_1m must be > 0 (got %g)", id, spec.OutputPer1M))
	}
	if spec.CachedInputPer1M != nil && *spec.CachedInputPer1M > spec.InputPer1M {
		anoms = append(anoms, fmt.Sprintf(
			"`%s`: cached_input_per_1m ($%g) exceeds input_per_1m ($%g)",
			id, *spec.CachedInputPer1M, spec.InputPer1M,
		))
	}
	return anoms
}

func checkPriceJump(id string, spec outputModelSpec, baselinePack *intel.Pack, maxJumpPct float64) []string {
	if baselinePack == nil {
		return nil
	}
	prev, ok := baselinePack.Models[id]
	if !ok {
		return nil
	}
	var anoms []string
	if prev.InputPer1M > 0 {
		if jump := relChangePct(prev.InputPer1M, spec.InputPer1M); jump > maxJumpPct {
			anoms = append(anoms, fmt.Sprintf(
				"`%s`: input_per_1m jumped %.2f%% > %.2f%% ($%g -> $%g)",
				id, jump, maxJumpPct, prev.InputPer1M, spec.InputPer1M,
			))
		}
	}
	if prev.OutputPer1M > 0 {
		if jump := relChangePct(prev.OutputPer1M, spec.OutputPer1M); jump > maxJumpPct {
			anoms = append(anoms, fmt.Sprintf(
				"`%s`: output_per_1m jumped %.2f%% > %.2f%% ($%g -> $%g)",
				id, jump, maxJumpPct, prev.OutputPer1M, spec.OutputPer1M,
			))
		}
	}
	return anoms
}

func checkModelCountDrop(baselinePack *intel.Pack, nextCount int, maxDropPct float64) []string {
	if baselinePack == nil || len(baselinePack.Models) < minBaselineForDropGuard {
		return nil
	}
	prevCount := len(baselinePack.Models)
	dropPct := (float64(prevCount-nextCount) / float64(prevCount)) * 100.0
	if dropPct > maxDropPct {
		return []string{fmt.Sprintf(
			"total model count dropped %.2f%% > %.2f%% (%d -> %d)",
			dropPct, maxDropPct, prevCount, nextCount,
		)}
	}
	return nil
}

func validateCandidatePack(candidateBytes []byte) []string {
	var anoms []string
	if len(candidateBytes) > intel.MaxResponseBytes {
		anoms = append(anoms, fmt.Sprintf(
			"pack size %d exceeds max %d bytes",
			len(candidateBytes), intel.MaxResponseBytes,
		))
	}
	if _, err := intel.Parse(candidateBytes); err != nil {
		anoms = append(anoms, fmt.Sprintf("pack schema/referential validation failed: %v", err))
	}
	return anoms
}

func symRelDiffPct(a, b float64) float64 {
	denom := math.Max(math.Abs(a), math.Abs(b))
	if denom == 0 {
		return 0
	}
	return (math.Abs(a-b) / denom) * 100.0
}

func relChangePct(oldVal, newVal float64) float64 {
	if oldVal <= 0 {
		return 0
	}
	return (math.Abs(newVal-oldVal) / oldVal) * 100.0
}

func countByProvider(models map[string]outputModelSpec) map[string]int {
	counts := make(map[string]int)
	for _, m := range models {
		counts[m.Provider]++
	}
	return counts
}

func formatProviderCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %d", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}

func packToOutputModels(p *intel.Pack) map[string]outputModelSpec {
	if p == nil {
		return map[string]outputModelSpec{}
	}
	out := make(map[string]outputModelSpec, len(p.Models))
	for id, m := range p.Models {
		out[id] = outputModelSpec{
			Provider:              m.Provider,
			Tier:                  m.Tier,
			InputPer1M:            round6(m.InputPer1M),
			OutputPer1M:           round6(m.OutputPer1M),
			CachedInputPer1M:      round6Ptr(m.CachedInputPer1M),
			CacheWritePer1M:       round6Ptr(m.CacheWritePer1M),
			SupportsPromptCaching: m.SupportsPromptCaching,
			SupportsBatch:         m.SupportsBatch,
			BatchDiscountPct:      round6Ptr(m.BatchDiscountPct),
			LosslessReplacement:   m.LosslessReplacement,
			DowngradeCandidates:   append([]string(nil), m.DowngradeCandidates...),
		}
	}
	return out
}

func diffModels(prev, next map[string]outputModelSpec) []modelDiff {
	keys := make(map[string]struct{}, len(prev)+len(next))
	for k := range prev {
		keys[k] = struct{}{}
	}
	for k := range next {
		keys[k] = struct{}{}
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	var diffs []modelDiff
	for _, k := range sorted {
		oldSpec, inOld := prev[k]
		newSpec, inNew := next[k]
		switch {
		case !inOld && inNew:
			diffs = append(diffs, modelDiff{
				ModelID: k,
				Kind:    "added",
				Details: []string{fmt.Sprintf("in $%g / out $%g (%s, %s)", newSpec.InputPer1M, newSpec.OutputPer1M, newSpec.Provider, newSpec.Tier)},
			})
		case inOld && !inNew:
			diffs = append(diffs, modelDiff{
				ModelID: k,
				Kind:    "removed",
				Details: []string{fmt.Sprintf("was in $%g / out $%g", oldSpec.InputPer1M, oldSpec.OutputPer1M)},
			})
		case !reflect.DeepEqual(oldSpec, newSpec):
			diffs = append(diffs, modelDiff{
				ModelID: k,
				Kind:    "changed",
				Details: describeSpecChanges(oldSpec, newSpec),
			})
		}
	}
	return diffs
}

func describeSpecChanges(a, b outputModelSpec) []string {
	var changes []string
	if a.Provider != b.Provider {
		changes = append(changes, fmt.Sprintf("provider: %s -> %s", a.Provider, b.Provider))
	}
	if a.Tier != b.Tier {
		changes = append(changes, fmt.Sprintf("tier: %s -> %s", a.Tier, b.Tier))
	}
	if a.InputPer1M != b.InputPer1M {
		changes = append(changes, fmt.Sprintf("input_per_1m: $%g -> $%g", a.InputPer1M, b.InputPer1M))
	}
	if a.OutputPer1M != b.OutputPer1M {
		changes = append(changes, fmt.Sprintf("output_per_1m: $%g -> $%g", a.OutputPer1M, b.OutputPer1M))
	}
	if !floatPtrEqual(a.CachedInputPer1M, b.CachedInputPer1M) {
		changes = append(changes, fmt.Sprintf("cached_input_per_1m: %s -> %s", fmtFloatPtr(a.CachedInputPer1M), fmtFloatPtr(b.CachedInputPer1M)))
	}
	if !floatPtrEqual(a.CacheWritePer1M, b.CacheWritePer1M) {
		changes = append(changes, fmt.Sprintf("cache_write_per_1m: %s -> %s", fmtFloatPtr(a.CacheWritePer1M), fmtFloatPtr(b.CacheWritePer1M)))
	}
	if a.SupportsPromptCaching != b.SupportsPromptCaching {
		changes = append(changes, fmt.Sprintf("supports_prompt_caching: %t -> %t", a.SupportsPromptCaching, b.SupportsPromptCaching))
	}
	if a.SupportsBatch != b.SupportsBatch {
		changes = append(changes, fmt.Sprintf("supports_batch: %t -> %t", a.SupportsBatch, b.SupportsBatch))
	}
	if !floatPtrEqual(a.BatchDiscountPct, b.BatchDiscountPct) {
		changes = append(changes, fmt.Sprintf("batch_discount_pct: %s -> %s", fmtPlainFloatPtr(a.BatchDiscountPct), fmtPlainFloatPtr(b.BatchDiscountPct)))
	}
	if a.LosslessReplacement != b.LosslessReplacement {
		changes = append(changes, fmt.Sprintf("lossless_replacement: %q -> %q", a.LosslessReplacement, b.LosslessReplacement))
	}
	if !reflect.DeepEqual(a.DowngradeCandidates, b.DowngradeCandidates) {
		changes = append(changes, fmt.Sprintf("downgrade_candidates: %v -> %v", a.DowngradeCandidates, b.DowngradeCandidates))
	}
	return changes
}

func floatPtrEqual(a, b *float64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func fmtFloatPtr(p *float64) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprintf("$%g", *p)
}

func fmtPlainFloatPtr(p *float64) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprintf("%g%%", *p)
}
