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
	tsPattern       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)
	providerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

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
	Provider              json.RawMessage `json:"provider"`
	Tier                  json.RawMessage `json:"tier"`
	InputPer1M            json.RawMessage `json:"input_per_1m"`
	OutputPer1M           json.RawMessage `json:"output_per_1m"`
	CachedInputPer1M      json.RawMessage `json:"cached_input_per_1m"`
	CacheWritePer1M       json.RawMessage `json:"cache_write_per_1m"`
	SupportsPromptCaching json.RawMessage `json:"supports_prompt_caching"`
	SupportsBatch         json.RawMessage `json:"supports_batch"`
	BatchDiscountPct      json.RawMessage `json:"batch_discount_pct"`
	LosslessReplacement   json.RawMessage `json:"lossless_replacement"`
	DowngradeCandidates   json.RawMessage `json:"downgrade_candidates"`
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
