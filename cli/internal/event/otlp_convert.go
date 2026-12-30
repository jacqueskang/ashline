package event

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	forbiddenOTLPKeys = map[string]struct{}{
		"prompt":                 {},
		"response":               {},
		"messages":               {},
		"input":                  {},
		"choices":                {},
		"content":                {},
		"headers":                {},
		"api_key":                {},
		"authorization":          {},
		"gen_ai.prompt":          {},
		"gen_ai.completion":      {},
		"gen_ai.input.messages":  {},
		"gen_ai.output.messages": {},
		"ai.prompt":              {},
		"ai.response.text":       {},
	}

	nonLLMGenAIOperations = map[string]struct{}{
		"execute_tool": {},
		"invoke_agent": {},
		"create_agent": {},
		"retrieval":    {},
		"workflow":     {},
		"chain":        {},
		"task":         {},
	}
)

func isGenericGenAICandidate(attrs map[string]otlpAnyVal) bool {
	if len(attrs) == 0 {
		return false
	}
	if op := strings.ToLower(strings.TrimSpace(firstOTLPString(attrs, "gen_ai.operation.name"))); op != "" {
		if _, skip := nonLLMGenAIOperations[op]; skip {
			return false
		}
	}
	if firstOTLPString(attrs, "gen_ai.provider.name", "gen_ai.system") == "" {
		return false
	}
	if firstOTLPString(attrs, "gen_ai.response.model", "gen_ai.request.model") == "" {
		return false
	}
	for _, k := range []string{
		"gen_ai.usage.input_tokens",
		"gen_ai.usage.prompt_tokens",
		"gen_ai.usage.output_tokens",
		"gen_ai.usage.completion_tokens",
	} {
		if _, ok := attrs[k]; ok {
			return true
		}
	}
	return false
}

func normalizeGenAIProvider(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "gcp.vertex_ai", "vertex_ai":
		return "vertex"
	case "aws.bedrock":
		return "bedrock"
	case "azure.ai.openai", "azure_openai":
		return "azure"
	case "google_genai", "gemini":
		return "google"
	default:
		return p
	}
}

func isAshlineOTLP(scopeName string, attrs map[string]otlpAnyVal) bool {
	if scopeName == OTLPScopeName {
		return true
	}
	if _, ok := attrs[OTLPMarkerAttr]; ok {
		return true
	}
	return false
}

func indexOTLPAttrs(kvs []otlpKV) map[string]otlpAnyVal {
	if len(kvs) == 0 {
		return nil
	}
	m := make(map[string]otlpAnyVal, len(kvs))
	for _, kv := range kvs {
		m[kv.Key] = kv.Value
	}
	return m
}

func indexAndCheckOTLPAttrs(kvs []otlpKV) (map[string]otlpAnyVal, bool) {
	if len(kvs) == 0 {
		return nil, false
	}
	m := make(map[string]otlpAnyVal, len(kvs))
	hasForbidden := false
	for _, kv := range kvs {
		if _, bad := forbiddenOTLPKeys[kv.Key]; bad {
			hasForbidden = true
		}
		m[kv.Key] = kv.Value
	}
	return m, hasForbidden
}

func fallbackOTLPEventID(tsNano uint64, appID, provider, model string, tokensIn, tokensOut int64) string {
	raw := fmt.Sprintf("%d|%s|%s|%s|%d|%d", tsNano, appID, provider, model, tokensIn, tokensOut)
	sum := sha256.Sum256([]byte(raw))
	return "otel:" + hex.EncodeToString(sum[:])[:24]
}

func buildEventFromOTLP(attrs, resAttrs map[string]otlpAnyVal, traceID, spanID string, startNano, endNano uint64, spanStatus *otlpSpanStatus, isAshline bool, opts OTLPParseOptions) (Event, error) {
	var ev Event
	ev.SchemaVersion = SchemaVersionV1

	if markerVal, ok := attrs[OTLPMarkerAttr]; ok {
		s, ok := asOTLPString(markerVal)
		if !ok || s != EventMarkerV1 {
			return ev, fmt.Errorf("unsupported %s", OTLPMarkerAttr)
		}
	}

	tsNano := endNano
	if tsNano == 0 {
		tsNano = startNano
	}
	if tsNano == 0 {
		return ev, errors.New("missing timestamp")
	}
	ev.TS = time.Unix(0, int64(tsNano)).UTC()

	appID := firstOTLPString(attrs, "ashline.app_id")
	if appID == "" {
		appID = firstOTLPString(resAttrs, "service.name")
	}
	if appID == "" {
		appID = "default"
	}
	if !validLen(appID, 1, 128) {
		return ev, errors.New("invalid app_id")
	}
	ev.AppID = appID

	var provider string
	if isAshline {
		provider = firstOTLPString(attrs, "gen_ai.provider.name", "ashline.provider")
	} else {
		provider = normalizeGenAIProvider(firstOTLPString(attrs, "gen_ai.provider.name", "gen_ai.system", "ashline.provider"))
	}
	if !validLen(provider, 1, 64) || !providerPattern.MatchString(provider) {
		return ev, errors.New("missing or invalid provider")
	}
	ev.Provider = provider

	var model string
	if isAshline {
		model = firstOTLPString(attrs, "gen_ai.response.model", "ashline.model")
	} else {
		model = firstOTLPString(attrs, "gen_ai.response.model", "gen_ai.request.model", "ashline.model")
	}
	if !validLen(model, 1, 128) {
		return ev, errors.New("missing or invalid model")
	}
	ev.Model = model

	var tokensIn, tokensOut int64
	var err error
	if isAshline {
		tokensIn, err = reqOTLPNonNegInt(attrs, "gen_ai.usage.input_tokens")
		if err != nil {
			return ev, err
		}
		tokensOut, err = reqOTLPNonNegInt(attrs, "gen_ai.usage.output_tokens")
		if err != nil {
			return ev, err
		}
	} else {
		ti, err := firstOTLPNonNegInt(attrs, "gen_ai.usage.input_tokens", "gen_ai.usage.prompt_tokens")
		if err != nil {
			return ev, err
		}
		to, err := firstOTLPNonNegInt(attrs, "gen_ai.usage.output_tokens", "gen_ai.usage.completion_tokens")
		if err != nil {
			return ev, err
		}
		if ti == nil && to == nil {
			return ev, errors.New("missing gen_ai usage tokens")
		}
		if ti != nil {
			tokensIn = *ti
		}
		if to != nil {
			tokensOut = *to
		}
	}
	ev.TokensIn = tokensIn
	ev.TokensOut = tokensOut

	eventID, ok := asOTLPString(attrs["ashline.event_id"])
	if !ok {
		if traceID != "" && spanID != "" {
			eventID = traceID + ":" + spanID
		} else if !isAshline {
			eventID = fallbackOTLPEventID(tsNano, appID, provider, model, tokensIn, tokensOut)
		}
	}
	if !validLen(eventID, 1, 128) {
		return ev, errors.New("missing or invalid event_id")
	}
	ev.EventID = eventID

	if ev.TokensCached, err = optOTLPNonNegInt(attrs, "gen_ai.usage.cache_read.input_tokens"); err != nil {
		return ev, err
	}
	if ev.TokensCacheWrite, err = optOTLPNonNegInt(attrs, "gen_ai.usage.cache_creation.input_tokens"); err != nil {
		return ev, err
	}
	ev.TokensReasoning, err = firstOTLPNonNegInt(attrs, "gen_ai.usage.reasoning_tokens", "ashline.tokens_reasoning")
	if err != nil {
		return ev, err
	}
	ev.ReasoningEffort = firstOTLPStringOpt(attrs, 32, "gen_ai.request.reasoning_effort", "ashline.reasoning_effort")
	ev.UsesTools, err = optOTLPBool(attrs, "ashline.uses_tools")
	if err != nil {
		return ev, err
	}
	ev.UsesStructuredOutput, err = optOTLPBool(attrs, "ashline.uses_structured_output")
	if err != nil {
		return ev, err
	}

	if opts.FeatureAttr != "" {
		ev.Feature = optOTLPString(attrs, opts.FeatureAttr, 128)
	}
	if ev.Feature == nil {
		ev.Feature = optOTLPString(attrs, "ashline.feature", 128)
	}
	if ev.Feature == nil && !isAshline {
		ev.Feature = firstOTLPStringOpt(attrs, 128, "gen_ai.agent.name", "traceloop.workflow.name")
	}
	ev.Team = optOTLPString(attrs, "ashline.team", 128)
	ev.Env = optOTLPString(attrs, "ashline.env", 64)
	if ev.Env == nil {
		if v := firstOTLPString(resAttrs, "deployment.environment.name", "deployment.environment"); validLen(v, 1, 64) {
			ev.Env = &v
		}
	}
	ev.SessionID = optOTLPString(attrs, "ashline.session_id", 128)

	if ev.LatencyMS, err = optOTLPNonNegInt(attrs, "ashline.latency_ms"); err != nil {
		return ev, err
	}
	if ev.LatencyMS == nil && startNano > 0 && endNano >= startNano {
		lat := int64((endNano - startNano) / 1_000_000)
		ev.LatencyMS = &lat
	}

	var sc *int64
	if isAshline {
		sc, err = optOTLPNonNegInt(attrs, "ashline.status_code")
	} else {
		sc, err = firstOTLPNonNegInt(attrs, "ashline.status_code", "http.response.status_code")
	}
	if err != nil {
		return ev, err
	} else if sc != nil {
		if *sc > 599 {
			return ev, errors.New("status_code out of range")
		}
		v := int(*sc)
		ev.StatusCode = &v
	}

	if ev.RetryCount, err = optOTLPNonNegInt(attrs, "ashline.retry_count"); err != nil {
		return ev, err
	}
	if ev.IsStream, err = optOTLPBool(attrs, "ashline.is_stream"); err != nil {
		return ev, err
	}
	if outcome := optOTLPString(attrs, "ashline.outcome_status", 32); outcome != nil {
		if _, ok := validOutcomes[*outcome]; !ok {
			return ev, errors.New("invalid outcome_status")
		}
		ev.OutcomeStatus = outcome
	} else if !isAshline {
		if (spanStatus != nil && spanStatus.Code.isError()) || firstOTLPString(attrs, "error.type") != "" {
			errStatus := "error"
			ev.OutcomeStatus = &errStatus
		}
	}
	ev.SDK = optOTLPString(attrs, "ashline.sdk", 64)

	return ev, nil
}

func asOTLPString(v otlpAnyVal) (string, bool) {
	if v.StringValue == nil {
		return "", false
	}
	return *v.StringValue, true
}

func firstOTLPString(attrs map[string]otlpAnyVal, keys ...string) string {
	for _, k := range keys {
		if v, ok := attrs[k]; ok {
			if s, ok := asOTLPString(v); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func optOTLPString(attrs map[string]otlpAnyVal, key string, maxLen int) *string {
	s := firstOTLPString(attrs, key)
	if !validLen(s, 1, maxLen) {
		return nil
	}
	return &s
}

func reqOTLPNonNegInt(attrs map[string]otlpAnyVal, key string) (int64, error) {
	v, ok := attrs[key]
	if !ok || v.IntValue == nil {
		return 0, fmt.Errorf("missing %s", key)
	}
	n := int64(*v.IntValue)
	if n < 0 {
		return 0, fmt.Errorf("negative %s", key)
	}
	return n, nil
}

func optOTLPNonNegInt(attrs map[string]otlpAnyVal, key string) (*int64, error) {
	v, ok := attrs[key]
	if !ok {
		return nil, nil
	}
	if v.IntValue == nil {
		return nil, fmt.Errorf("invalid %s", key)
	}
	n := int64(*v.IntValue)
	if n < 0 {
		return nil, fmt.Errorf("negative %s", key)
	}
	return &n, nil
}

func firstOTLPNonNegInt(attrs map[string]otlpAnyVal, keys ...string) (*int64, error) {
	for _, key := range keys {
		if _, ok := attrs[key]; ok {
			return optOTLPNonNegInt(attrs, key)
		}
	}
	return nil, nil
}

func firstOTLPStringOpt(attrs map[string]otlpAnyVal, maxLen int, keys ...string) *string {
	for _, key := range keys {
		if value := optOTLPString(attrs, key, maxLen); value != nil {
			return value
		}
	}
	return nil
}

func optOTLPBool(attrs map[string]otlpAnyVal, key string) (*bool, error) {
	value, ok := attrs[key]
	if !ok {
		return nil, nil
	}
	if value.BoolValue == nil {
		return nil, fmt.Errorf("invalid %s", key)
	}
	b := *value.BoolValue
	return &b, nil
}

func validLen(s string, minLen, maxLen int) bool {
	n := utf8.RuneCountInString(s)
	return n >= minLen && n <= maxLen
}
