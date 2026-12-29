package intel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"time"
	"unicode/utf8"
)

var (
	tsPattern          = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)
	dateOrTSPattern    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2}))?$`)
	providerPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	modelFamilyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*$`)
	supportedAPIs      = map[string]struct{}{"chat.completions": {}, "responses": {}, "messages": {}, "batch": {}}
	modelStatuses      = map[string]struct{}{"active": {}, "deprecated": {}}
	regionScopes       = map[string]struct{}{"global": {}, "regional": {}}
	bestForTags        = map[string]struct{}{"classification": {}, "extraction": {}, "coding": {}, "reasoning": {}, "long_context": {}, "multimodal": {}, "general": {}}

	validTiers = map[string]struct{}{
		"flagship":  {},
		"mid":       {},
		"mini":      {},
		"nano":      {},
		"reasoning": {},
	}
)

type rawPack struct {
	SchemaVersion json.RawMessage            `json:"schema_version"`
	PackVersion   json.RawMessage            `json:"pack_version"`
	GeneratedAt   json.RawMessage            `json:"generated_at"`
	Currency      json.RawMessage            `json:"currency"`
	Models        map[string]json.RawMessage `json:"models"`
}

type rawModelSpec struct {
	Provider                    json.RawMessage `json:"provider"`
	Tier                        json.RawMessage `json:"tier"`
	InputPer1M                  json.RawMessage `json:"input_per_1m"`
	OutputPer1M                 json.RawMessage `json:"output_per_1m"`
	CachedInputPer1M            json.RawMessage `json:"cached_input_per_1m"`
	CacheWritePer1M             json.RawMessage `json:"cache_write_per_1m"`
	SupportsPromptCaching       json.RawMessage `json:"supports_prompt_caching"`
	SupportsBatch               json.RawMessage `json:"supports_batch"`
	BatchDiscountPct            json.RawMessage `json:"batch_discount_pct"`
	LosslessReplacement         json.RawMessage `json:"lossless_replacement"`
	DowngradeCandidates         json.RawMessage `json:"downgrade_candidates"`
	CanonicalModel              json.RawMessage `json:"canonical_model"`
	RegionScope                 json.RawMessage `json:"region_scope"`
	SupportsReasoning           json.RawMessage `json:"supports_reasoning"`
	ReasoningEffortLevels       json.RawMessage `json:"reasoning_effort_levels"`
	MinCacheTokens              json.RawMessage `json:"min_cache_tokens"`
	MaxContextTokens            json.RawMessage `json:"max_context_tokens"`
	SupportsToolCalling         json.RawMessage `json:"supports_tool_calling"`
	SupportsStructuredOutputs   json.RawMessage `json:"supports_structured_outputs"`
	SupportedAPIs               json.RawMessage `json:"supported_apis"`
	Status                      json.RawMessage `json:"status"`
	DeprecatedDate              json.RawMessage `json:"deprecated_date"`
	ReleaseDate                 json.RawMessage `json:"release_date"`
	ModelFamily                 json.RawMessage `json:"model_family"`
	LongContextThresholdTokens  json.RawMessage `json:"long_context_threshold_tokens"`
	LongContextInputPer1M       json.RawMessage `json:"long_context_input_per_1m"`
	LongContextOutputPer1M      json.RawMessage `json:"long_context_output_per_1m"`
	LongContextCachedInputPer1M json.RawMessage `json:"long_context_cached_input_per_1m"`
	LongContextCacheWritePer1M  json.RawMessage `json:"long_context_cache_write_per_1m"`
	BestForTags                 json.RawMessage `json:"best_for_tags"`
}

// Parse strictly validates raw JSON bytes against schema/intel.v1.json.
func Parse(data []byte) (*Pack, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw rawPack
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("trailing data after json object")
	}

	schemaVersion, err := decodeRequiredString("schema_version", raw.SchemaVersion, 1, 16)
	if err != nil {
		return nil, err
	}
	if schemaVersion != SchemaVersionV1 {
		return nil, fmt.Errorf("unsupported schema_version: %q", schemaVersion)
	}

	packVersion, err := decodeRequiredString("pack_version", raw.PackVersion, 1, 64)
	if err != nil {
		return nil, err
	}

	genStr, err := decodeRequiredString("generated_at", raw.GeneratedAt, 1, 64)
	if err != nil {
		return nil, err
	}
	if !tsPattern.MatchString(genStr) {
		return nil, fmt.Errorf("invalid generated_at format: %q", genStr)
	}
	genAt, err := time.Parse(time.RFC3339Nano, genStr)
	if err != nil {
		return nil, fmt.Errorf("invalid generated_at value: %w", err)
	}

	currency, err := decodeRequiredString("currency", raw.Currency, 1, 16)
	if err != nil {
		return nil, err
	}
	if currency != CurrencyUSD {
		return nil, fmt.Errorf("unsupported currency: %q", currency)
	}

	if len(raw.Models) == 0 {
		return nil, errors.New("field \"models\" must be a non-empty object")
	}

	models := make(map[string]ModelSpec, len(raw.Models))
	for modelID, rawSpecBytes := range raw.Models {
		idLen := utf8.RuneCountInString(modelID)
		if idLen < 1 || idLen > 128 {
			return nil, fmt.Errorf("model ID %q length %d outside [1,128]", modelID, idLen)
		}
		spec, err := parseModelSpec(modelID, rawSpecBytes)
		if err != nil {
			return nil, err
		}
		models[modelID] = spec
	}

	for modelID, spec := range models {
		if spec.LosslessReplacement != "" {
			if _, ok := models[spec.LosslessReplacement]; !ok {
				return nil, fmt.Errorf("model %q references unknown lossless_replacement %q", modelID, spec.LosslessReplacement)
			}
		}
		for _, cand := range spec.DowngradeCandidates {
			if _, ok := models[cand]; !ok {
				return nil, fmt.Errorf("model %q references unknown downgrade_candidate %q", modelID, cand)
			}
		}
	}

	return &Pack{
		SchemaVersion: schemaVersion,
		PackVersion:   packVersion,
		GeneratedAt:   genAt.UTC(),
		Currency:      currency,
		Models:        models,
	}, nil
}

func parseModelSpec(modelID string, data []byte) (ModelSpec, error) {
	var spec ModelSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw rawModelSpec
	if err := dec.Decode(&raw); err != nil {
		return spec, fmt.Errorf("model %q invalid spec: %w", modelID, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return spec, fmt.Errorf("model %q has trailing data", modelID)
	}

	prefix := fmt.Sprintf("models.%s.", modelID)
	var err error

	spec.Provider, err = decodeRequiredString(prefix+"provider", raw.Provider, 1, 64)
	if err != nil {
		return spec, err
	}
	if !providerPattern.MatchString(spec.Provider) {
		return spec, fmt.Errorf("invalid %sprovider format: %q", prefix, spec.Provider)
	}

	spec.Tier, err = decodeRequiredString(prefix+"tier", raw.Tier, 1, 32)
	if err != nil {
		return spec, err
	}
	if _, ok := validTiers[spec.Tier]; !ok {
		return spec, fmt.Errorf("invalid %stier: %q", prefix, spec.Tier)
	}

	spec.InputPer1M, err = decodeRequiredFloat(prefix+"input_per_1m", raw.InputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	spec.OutputPer1M, err = decodeRequiredFloat(prefix+"output_per_1m", raw.OutputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}

	spec.CachedInputPer1M, err = decodeOptionalFloat(prefix+"cached_input_per_1m", raw.CachedInputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	spec.CacheWritePer1M, err = decodeOptionalFloat(prefix+"cache_write_per_1m", raw.CacheWritePer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}

	supportsCaching, err := decodeOptionalBool(prefix+"supports_prompt_caching", raw.SupportsPromptCaching)
	if err != nil {
		return spec, err
	}
	if supportsCaching != nil {
		spec.SupportsPromptCaching = *supportsCaching
	}

	supportsBatch, err := decodeOptionalBool(prefix+"supports_batch", raw.SupportsBatch)
	if err != nil {
		return spec, err
	}
	if supportsBatch != nil {
		spec.SupportsBatch = *supportsBatch
	}

	spec.BatchDiscountPct, err = decodeOptionalFloat(prefix+"batch_discount_pct", raw.BatchDiscountPct, 0, 100)
	if err != nil {
		return spec, err
	}

	lossless, err := decodeOptionalString(prefix+"lossless_replacement", raw.LosslessReplacement, 1, 128)
	if err != nil {
		return spec, err
	}
	if lossless != nil {
		spec.LosslessReplacement = *lossless
	}

	spec.DowngradeCandidates, err = decodeOptionalStringSlice(prefix+"downgrade_candidates", raw.DowngradeCandidates, 1, 128)
	if err != nil {
		return spec, err
	}

	spec.CanonicalModel, err = decodeOptionalStringValue(prefix+"canonical_model", raw.CanonicalModel, 1, 128)
	if err != nil {
		return spec, err
	}
	spec.RegionScope, err = decodeOptionalEnum(prefix+"region_scope", raw.RegionScope, regionScopes)
	if err != nil {
		return spec, err
	}
	if spec.SupportsReasoning, err = decodeOptionalBoolValue(prefix+"supports_reasoning", raw.SupportsReasoning); err != nil {
		return spec, err
	}
	if len(raw.ReasoningEffortLevels) > 0 {
		spec.ReasoningEffortLevels, err = decodeOptionalStringSlice(prefix+"reasoning_effort_levels", raw.ReasoningEffortLevels, 1, 32)
		if err != nil {
			return spec, err
		}
		if len(spec.ReasoningEffortLevels) == 0 {
			return spec, fmt.Errorf("field %q must not be empty", prefix+"reasoning_effort_levels")
		}
	}
	spec.MinCacheTokens, err = decodeOptionalInt64(prefix+"min_cache_tokens", raw.MinCacheTokens, 0, math.MaxInt64)
	if err != nil {
		return spec, err
	}
	spec.MaxContextTokens, err = decodeOptionalInt64(prefix+"max_context_tokens", raw.MaxContextTokens, 1, math.MaxInt64)
	if err != nil {
		return spec, err
	}
	if spec.SupportsToolCalling, err = decodeOptionalBoolValue(prefix+"supports_tool_calling", raw.SupportsToolCalling); err != nil {
		return spec, err
	}
	if spec.SupportsStructuredOutputs, err = decodeOptionalBoolValue(prefix+"supports_structured_outputs", raw.SupportsStructuredOutputs); err != nil {
		return spec, err
	}
	spec.SupportedAPIs, err = decodeOptionalEnumSlice(prefix+"supported_apis", raw.SupportedAPIs, supportedAPIs, 1, 32, 0)
	if err != nil {
		return spec, err
	}
	spec.Status, err = decodeOptionalEnum(prefix+"status", raw.Status, modelStatuses)
	if err != nil {
		return spec, err
	}
	spec.DeprecatedDate, err = decodeOptionalStringValue(prefix+"deprecated_date", raw.DeprecatedDate, 10, 64)
	if err != nil {
		return spec, err
	}
	if spec.DeprecatedDate != "" && !dateOrTSPattern.MatchString(spec.DeprecatedDate) {
		return spec, fmt.Errorf("invalid %sdeprecated_date format: %q", prefix, spec.DeprecatedDate)
	}
	spec.ReleaseDate, err = decodeOptionalStringValue(prefix+"release_date", raw.ReleaseDate, 10, 64)
	if err != nil {
		return spec, err
	}
	if spec.ReleaseDate != "" && !dateOrTSPattern.MatchString(spec.ReleaseDate) {
		return spec, fmt.Errorf("invalid %srelease_date format: %q", prefix, spec.ReleaseDate)
	}
	spec.ModelFamily, err = decodeOptionalStringValue(prefix+"model_family", raw.ModelFamily, 1, 64)
	if err != nil {
		return spec, err
	}
	if spec.ModelFamily != "" && !modelFamilyPattern.MatchString(spec.ModelFamily) {
		return spec, fmt.Errorf("invalid %smodel_family format: %q", prefix, spec.ModelFamily)
	}
	spec.LongContextThresholdTokens, err = decodeOptionalInt64(prefix+"long_context_threshold_tokens", raw.LongContextThresholdTokens, 1, math.MaxInt64)
	if err != nil {
		return spec, err
	}
	spec.LongContextInputPer1M, err = decodeOptionalFloat(prefix+"long_context_input_per_1m", raw.LongContextInputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	spec.LongContextOutputPer1M, err = decodeOptionalFloat(prefix+"long_context_output_per_1m", raw.LongContextOutputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	spec.LongContextCachedInputPer1M, err = decodeOptionalFloat(prefix+"long_context_cached_input_per_1m", raw.LongContextCachedInputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	spec.LongContextCacheWritePer1M, err = decodeOptionalFloat(prefix+"long_context_cache_write_per_1m", raw.LongContextCacheWritePer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	hasLongCtxPrice := spec.LongContextInputPer1M != nil ||
		spec.LongContextOutputPer1M != nil ||
		spec.LongContextCachedInputPer1M != nil ||
		spec.LongContextCacheWritePer1M != nil
	if spec.LongContextThresholdTokens != nil || hasLongCtxPrice {
		if spec.LongContextThresholdTokens == nil || spec.LongContextInputPer1M == nil || spec.LongContextOutputPer1M == nil {
			return spec, fmt.Errorf("model %q long_context pricing requires long_context_threshold_tokens, long_context_input_per_1m, and long_context_output_per_1m", modelID)
		}
	}
	spec.BestForTags, err = decodeOptionalEnumSlice(prefix+"best_for_tags", raw.BestForTags, bestForTags, 1, 32, 3)
	if err != nil {
		return spec, err
	}

	return spec, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeRequiredString(name string, raw json.RawMessage, minLen, maxLen int) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("missing required field %q", name)
	}
	if isJSONNull(raw) {
		return "", fmt.Errorf("field %q must be a string, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("field %q must be a string", name)
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("invalid string field %q: %w", name, err)
	}
	n := utf8.RuneCountInString(s)
	if n < minLen || n > maxLen {
		return "", fmt.Errorf("field %q length %d outside [%d,%d]", name, n, minLen, maxLen)
	}
	return s, nil
}

func decodeOptionalString(name string, raw json.RawMessage, minLen, maxLen int) (*string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	s, err := decodeRequiredString(name, raw, minLen, maxLen)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func decodeOptionalStringValue(name string, raw json.RawMessage, minLen, maxLen int) (string, error) {
	value, err := decodeOptionalString(name, raw, minLen, maxLen)
	if err != nil || value == nil {
		return "", err
	}
	return *value, nil
}

func decodeOptionalEnum(name string, raw json.RawMessage, allowed map[string]struct{}) (string, error) {
	value, err := decodeOptionalStringValue(name, raw, 1, 64)
	if err != nil || value == "" {
		return "", err
	}
	if _, ok := allowed[value]; !ok {
		return "", fmt.Errorf("invalid field %q value: %q", name, value)
	}
	return value, nil
}

func decodeOptionalBoolValue(name string, raw json.RawMessage) (bool, error) {
	value, err := decodeOptionalBool(name, raw)
	if err != nil || value == nil {
		return false, err
	}
	return *value, nil
}

func decodeOptionalInt64(name string, raw json.RawMessage, minVal, maxVal int64) (*int64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if isJSONNull(raw) {
		return nil, fmt.Errorf("field %q must be an integer, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil, fmt.Errorf("field %q must be an integer", name)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("invalid integer field %q: %w", name, err)
	}
	number, ok := decoded.(json.Number)
	if !ok {
		return nil, fmt.Errorf("field %q must be an integer", name)
	}
	parsed, err := number.Int64()
	if err != nil {
		return nil, fmt.Errorf("field %q must be an integer", name)
	}
	if parsed < minVal || parsed > maxVal {
		return nil, fmt.Errorf("field %q value %d outside [%d,%d]", name, parsed, minVal, maxVal)
	}
	return &parsed, nil
}

func decodeRequiredFloat(name string, raw json.RawMessage, minVal, maxVal float64) (float64, error) {
	if len(raw) == 0 {
		return 0, fmt.Errorf("missing required field %q", name)
	}
	if isJSONNull(raw) {
		return 0, fmt.Errorf("field %q must be a number, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[' {
		return 0, fmt.Errorf("field %q must be a number", name)
	}
	var v float64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return 0, fmt.Errorf("invalid number field %q: %w", name, err)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("field %q must be finite", name)
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("field %q value %v outside [%v,%v]", name, v, minVal, maxVal)
	}
	return v, nil
}

func decodeOptionalFloat(name string, raw json.RawMessage, minVal, maxVal float64) (*float64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	v, err := decodeRequiredFloat(name, raw, minVal, maxVal)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func decodeOptionalBool(name string, raw json.RawMessage) (*bool, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if isJSONNull(raw) {
		return nil, fmt.Errorf("field %q must be a boolean, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if !bytes.Equal(trimmed, []byte("true")) && !bytes.Equal(trimmed, []byte("false")) {
		return nil, fmt.Errorf("field %q must be a boolean", name)
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err != nil {
		return nil, fmt.Errorf("invalid boolean field %q: %w", name, err)
	}
	return &b, nil
}

func decodeOptionalStringSlice(name string, raw json.RawMessage, minLen, maxLen int) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if isJSONNull(raw) {
		return nil, fmt.Errorf("field %q must be an array, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("field %q must be an array", name)
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawItems); err != nil {
		return nil, fmt.Errorf("invalid array field %q: %w", name, err)
	}
	items := make([]string, 0, len(rawItems))
	seen := make(map[string]struct{}, len(rawItems))
	for i, ri := range rawItems {
		s, err := decodeRequiredString(fmt.Sprintf("%s[%d]", name, i), ri, minLen, maxLen)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[s]; dup {
			return nil, fmt.Errorf("field %q contains duplicate entry %q", name, s)
		}
		seen[s] = struct{}{}
		items = append(items, s)
	}
	return items, nil
}

func decodeOptionalEnumSlice(name string, raw json.RawMessage, allowed map[string]struct{}, minLen, maxLen, maxItems int) ([]string, error) {
	items, err := decodeOptionalStringSlice(name, raw, minLen, maxLen)
	if err != nil {
		return nil, err
	}
	if maxItems > 0 && len(items) > maxItems {
		return nil, fmt.Errorf("field %q has %d items; maximum is %d", name, len(items), maxItems)
	}
	for i, item := range items {
		if _, ok := allowed[item]; !ok {
			return nil, fmt.Errorf("field %q item %d has invalid value %q", name, i, item)
		}
	}
	return items, nil
}
