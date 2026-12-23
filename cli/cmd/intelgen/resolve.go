package main

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

var (
	nonChatSubstrings = []string{
		"-tts", "-image", "-embedding", "-embed", "-whisper",
		"-transcribe", "-realtime", "-audio", "-live-preview",
		"text-embedding", "dall-e", "voxtral",
	}
	nonChatPrefixes = []string{"tts-", "whisper-", "sora-", "imagen-", "veo-"}
)

func resolveCuratedModels(
	curated *curatedFile,
	mdev map[string]modelsDevProvider,
	liteLLM map[string]json.RawMessage,
	baselinePack *intel.Pack,
	cfg config,
) (map[string]outputModelSpec, runStats, []string) {
	modelIDs := make([]string, 0, len(curated.Models))
	for id := range curated.Models {
		modelIDs = append(modelIDs, id)
	}
	sort.Strings(modelIDs)

	outModels := make(map[string]outputModelSpec, len(modelIDs))
	stats := runStats{curated: len(modelIDs)}
	var anomalies []string

	for _, id := range modelIDs {
		spec, resolved, modelAnoms := resolveCuratedModel(id, curated.Models[id], mdev, liteLLM, baselinePack, cfg, &stats)
		if resolved {
			outModels[id] = spec
		}
		anomalies = append(anomalies, modelAnoms...)
	}
	return outModels, stats, anomalies
}

func resolveCuratedModel(
	id string,
	cm curatedModel,
	mdev map[string]modelsDevProvider,
	liteLLM map[string]json.RawMessage,
	baselinePack *intel.Pack,
	cfg config,
	stats *runStats,
) (outputModelSpec, bool, []string) {
	hasPriceOverride := cm.Overrides != nil && (cm.Overrides.InputPer1M != nil || cm.Overrides.OutputPer1M != nil)
	if hasPriceOverride {
		stats.overrides++
	}

	spec := outputModelSpec{
		Provider:              cm.Provider,
		Tier:                  cm.Tier,
		SupportsPromptCaching: cm.SupportsPromptCaching,
		SupportsBatch:         cm.SupportsBatch,
		BatchDiscountPct:      cloneFloatPtr(cm.DefaultBatchDiscountPct),
		LosslessReplacement:   cm.LosslessReplacement,
		DowngradeCandidates:   append([]string(nil), cm.DowngradeCandidates...),
	}

	var resolved bool
	var modelAnoms []string

	switch {
	case hasPriceOverride && cm.Overrides.InputPer1M != nil && cm.Overrides.OutputPer1M != nil:
		applyOverrides(&spec, cm.Overrides)
		resolved = true
	case cm.StaticPrice != nil:
		stats.static++
		if cm.StaticPrice.InputPer1M == nil || cm.StaticPrice.OutputPer1M == nil {
			modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: static_price missing input_per_1m or output_per_1m", id))
		} else {
			spec.InputPer1M = round6(*cm.StaticPrice.InputPer1M)
			spec.OutputPer1M = round6(*cm.StaticPrice.OutputPer1M)
			spec.CachedInputPer1M = round6Ptr(cm.StaticPrice.CachedInputPer1M)
			spec.CacheWritePer1M = round6Ptr(cm.StaticPrice.CacheWritePer1M)
			resolved = true
		}
	case cm.Upstream != nil && (cm.Upstream.ModelsDev != "" || cm.Upstream.LiteLLM != ""):
		resolved, modelAnoms = resolveFromUpstream(id, cm, mdev, liteLLM, cfg, hasPriceOverride, &spec, stats)
	default:
		modelAnoms = append(modelAnoms, fmt.Sprintf("`%s`: no upstream, static_price, or complete overrides configured", id))
	}

	if resolved && cm.Overrides != nil {
		applyOverrides(&spec, cm.Overrides)
	}
	if !resolved {
		return spec, false, modelAnoms
	}

	modelAnoms = append(modelAnoms, checkPriceSanity(id, spec)...)
	if !hasPriceOverride {
		modelAnoms = append(modelAnoms, checkPriceJump(id, spec, baselinePack, cfg.maxJumpPct)...)
	}
	return spec, true, modelAnoms
}

func resolveFromUpstream(
	id string,
	cm curatedModel,
	mdev map[string]modelsDevProvider,
	liteLLM map[string]json.RawMessage,
	cfg config,
	hasPriceOverride bool,
	spec *outputModelSpec,
	stats *runStats,
) (bool, []string) {
	hasMDKey := cm.Upstream.ModelsDev != ""
	hasLLKey := cm.Upstream.LiteLLM != ""

	var mdCost *modelsDevCost
	var mdErr error
	if hasMDKey {
		mdCost, mdErr = lookupModelsDev(mdev, cm.Upstream.ModelsDev)
	}
	var llEntry *liteLLMEntry
	var llErr error
	if hasLLKey {
		llEntry, llErr = lookupLiteLLM(liteLLM, cm.Upstream.LiteLLM)
	}

	var anoms []string
	switch {
	case hasMDKey && hasLLKey:
		stats.dual++
		if mdErr != nil {
			anoms = append(anoms, fmt.Sprintf("`%s`: models.dev lookup failed (%s): %v", id, cm.Upstream.ModelsDev, mdErr))
		}
		if llErr != nil {
			anoms = append(anoms, fmt.Sprintf("`%s`: litellm lookup failed (%s): %v", id, cm.Upstream.LiteLLM, llErr))
		}
		if mdErr != nil || llErr != nil {
			return false, anoms
		}
		mdIn, mdOut := round6(*mdCost.Input), round6(*mdCost.Output)
		llIn, llOut := round6(*llEntry.InputCostPerToken*1_000_000), round6(*llEntry.OutputCostPerToken*1_000_000)
		if !hasPriceOverride {
			anoms = append(anoms, checkDualSourceDiff(id, mdIn, llIn, mdOut, llOut, cfg.maxSourceDiff)...)
		}
		spec.InputPer1M, spec.OutputPer1M = mdIn, mdOut
		populateCacheFromDual(spec, mdCost, llEntry)
		applyLiteLLMBatch(spec, llEntry)
		return true, anoms
	case hasMDKey:
		stats.single++
		if mdErr != nil {
			return false, []string{fmt.Sprintf("`%s`: models.dev lookup failed (%s): %v", id, cm.Upstream.ModelsDev, mdErr)}
		}
		spec.InputPer1M, spec.OutputPer1M = round6(*mdCost.Input), round6(*mdCost.Output)
		spec.CachedInputPer1M = round6Ptr(mdCost.CacheRead)
		spec.CacheWritePer1M = round6Ptr(mdCost.CacheWrite)
		return true, nil
	default:
		stats.single++
		if llErr != nil {
			return false, []string{fmt.Sprintf("`%s`: litellm lookup failed (%s): %v", id, cm.Upstream.LiteLLM, llErr)}
		}
		spec.InputPer1M = round6(*llEntry.InputCostPerToken * 1_000_000)
		spec.OutputPer1M = round6(*llEntry.OutputCostPerToken * 1_000_000)
		if llEntry.CacheReadInputTokenCost != nil {
			v := round6(*llEntry.CacheReadInputTokenCost * 1_000_000)
			spec.CachedInputPer1M = &v
		}
		if llEntry.CacheCreationInputTokenCost != nil {
			v := round6(*llEntry.CacheCreationInputTokenCost * 1_000_000)
			spec.CacheWritePer1M = &v
		}
		applyLiteLLMBatch(spec, llEntry)
		return true, nil
	}
}

func populateCacheFromDual(spec *outputModelSpec, mdCost *modelsDevCost, llEntry *liteLLMEntry) {
	if mdCost.CacheRead != nil {
		spec.CachedInputPer1M = round6Ptr(mdCost.CacheRead)
	} else if llEntry.CacheReadInputTokenCost != nil {
		v := round6(*llEntry.CacheReadInputTokenCost * 1_000_000)
		spec.CachedInputPer1M = &v
	}
	if mdCost.CacheWrite != nil {
		spec.CacheWritePer1M = round6Ptr(mdCost.CacheWrite)
	} else if llEntry.CacheCreationInputTokenCost != nil {
		v := round6(*llEntry.CacheCreationInputTokenCost * 1_000_000)
		spec.CacheWritePer1M = &v
	}
}

func applyOverrides(spec *outputModelSpec, ov *modelOverrides) {
	if ov.InputPer1M != nil {
		spec.InputPer1M = round6(*ov.InputPer1M)
	}
	if ov.OutputPer1M != nil {
		spec.OutputPer1M = round6(*ov.OutputPer1M)
	}
	if ov.CachedInputPer1M != nil {
		spec.CachedInputPer1M = round6Ptr(ov.CachedInputPer1M)
	}
	if ov.CacheWritePer1M != nil {
		spec.CacheWritePer1M = round6Ptr(ov.CacheWritePer1M)
	}
	if ov.SupportsPromptCaching != nil {
		spec.SupportsPromptCaching = *ov.SupportsPromptCaching
	}
	if ov.SupportsBatch != nil {
		spec.SupportsBatch = *ov.SupportsBatch
	}
	if ov.BatchDiscountPct != nil {
		spec.BatchDiscountPct = cloneFloatPtr(ov.BatchDiscountPct)
	}
}

func ingestAutoProviders(
	curated *curatedFile,
	mdev map[string]modelsDevProvider,
	liteLLM map[string]json.RawMessage,
	baselinePack *intel.Pack,
	cfg config,
	outModels map[string]outputModelSpec,
	stats *runStats,
) []string {
	var anomalies []string
	for _, rawProv := range curated.AutoProviders {
		prov := strings.ToLower(strings.TrimSpace(rawProv))
		mdProv, ok := mdev[prov]
		if !ok {
			mdProv, ok = mdev[rawProv]
		}
		if !ok {
			anomalies = append(anomalies, fmt.Sprintf("auto_provider %q not found in models.dev", prov))
			continue
		}

		autoIDs := make([]string, 0, len(mdProv.Models))
		for id := range mdProv.Models {
			autoIDs = append(autoIDs, id)
		}
		sort.Strings(autoIDs)

		for _, id := range autoIDs {
			if _, exists := outModels[id]; exists {
				continue
			}
			m := mdProv.Models[id]
			if !isAutoTextModel(id, m) {
				continue
			}
			if reason := validateAutoModelEntry(prov, id, m); reason != "" {
				stats.skippedAuto = append(stats.skippedAuto, reason)
				continue
			}

			out := round6(*m.Cost.Output)
			spec := outputModelSpec{
				Provider:    prov,
				Tier:        assignAutoTier(id, out),
				InputPer1M:  round6(*m.Cost.Input),
				OutputPer1M: out,
			}
			if m.Cost.CacheRead != nil && *m.Cost.CacheRead > 0 && *m.Cost.CacheRead < *m.Cost.Input {
				spec.CachedInputPer1M = round6Ptr(m.Cost.CacheRead)
				spec.SupportsPromptCaching = true
			}
			if m.Cost.CacheWrite != nil && *m.Cost.CacheWrite > 0 {
				spec.CacheWritePer1M = round6Ptr(m.Cost.CacheWrite)
			}
			enrichAutoBatch(prov, id, liteLLM, &spec)
			anomalies = append(anomalies, checkPriceJump(id, spec, baselinePack, cfg.maxJumpPct)...)
			outModels[id] = spec
			stats.auto++
		}
	}
	return anomalies
}

func validateAutoModelEntry(prov, id string, m modelsDevModel) string {
	idLen := utf8.RuneCountInString(id)
	if idLen < 1 || idLen > 128 {
		return fmt.Sprintf("`%s/%s`: model ID length %d outside [1,128]", prov, id, idLen)
	}
	if m.Cost.CacheRead != nil && (*m.Cost.CacheRead < 0 || *m.Cost.CacheRead > *m.Cost.Input) {
		return fmt.Sprintf("`%s/%s`: invalid cache_read ($%g) relative to input ($%g)", prov, id, *m.Cost.CacheRead, *m.Cost.Input)
	}
	if m.Cost.CacheWrite != nil && *m.Cost.CacheWrite < 0 {
		return fmt.Sprintf("`%s/%s`: negative cache_write ($%g)", prov, id, *m.Cost.CacheWrite)
	}
	return ""
}

func enrichAutoBatch(prov, id string, liteLLM map[string]json.RawMessage, spec *outputModelSpec) {
	if len(liteLLM) == 0 {
		return
	}
	candidates := []string{id, prov + "/" + id}
	if prov == "google" {
		candidates = append(candidates, "gemini/"+id)
	}
	for _, key := range candidates {
		if llEntry, err := lookupLiteLLM(liteLLM, key); err == nil {
			applyLiteLLMBatch(spec, llEntry)
			return
		}
	}
}

func isAutoTextModel(id string, m modelsDevModel) bool {
	if m.Cost == nil || m.Cost.Input == nil || m.Cost.Output == nil {
		return false
	}
	if *m.Cost.Input <= 0 || *m.Cost.Output <= 0 {
		return false
	}
	if m.Modalities != nil && len(m.Modalities.Output) > 0 {
		hasText := false
		for _, outMod := range m.Modalities.Output {
			if strings.EqualFold(strings.TrimSpace(outMod), "text") {
				hasText = true
				break
			}
		}
		if !hasText {
			return false
		}
	}
	lower := strings.ToLower(id)
	for _, pfx := range nonChatPrefixes {
		if strings.HasPrefix(lower, pfx) {
			return false
		}
	}
	for _, sub := range nonChatSubstrings {
		if strings.Contains(lower, sub) {
			return false
		}
	}
	return true
}

func assignAutoTier(id string, outputPer1M float64) string {
	lower := strings.ToLower(id)
	for _, pfx := range []string{"o1", "o3", "o4"} {
		if lower == pfx ||
			strings.HasPrefix(lower, pfx+"-") ||
			strings.HasPrefix(lower, pfx+".") ||
			strings.HasPrefix(lower, pfx+"_") {
			return "reasoning"
		}
	}
	if strings.Contains(lower, "reasoner") || strings.Contains(lower, "-r1") {
		return "reasoning"
	}
	switch {
	case outputPer1M <= 0.6:
		return "nano"
	case outputPer1M <= 5.0:
		return "mini"
	case outputPer1M <= 15.0:
		return "mid"
	default:
		return "flagship"
	}
}

func round6(v float64) float64 {
	r := math.Round(v*1_000_000) / 1_000_000
	if r == 0 {
		return 0
	}
	return r
}

func round6Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := round6(*p)
	return &v
}

func cloneFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
