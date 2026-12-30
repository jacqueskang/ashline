package event

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const DefaultFeatureAttr = "gen_ai.agent.name"

var (
	providerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	errMissingUsage = errors.New("missing inference input or output token count")
)

var sensitiveFeatureKeys = []string{
	"api_key", "authorization", "choices", "content", "headers", "input", "messages",
	"output", "prompt", "request.body", "response", "http.request.body", "http.response.body",
	"http.request.header", "http.response.header", "url.full", "url.query",
	"gen_ai.prompt", "gen_ai.completion", "gen_ai.input.messages", "gen_ai.output.messages",
	"gen_ai.system_instructions", "gen_ai.tool.definitions", "gen_ai.tool.call.arguments",
	"gen_ai.tool.call.result", "gen_ai.request.instructions", "gen_ai.request.messages",
	"gen_ai.request.response_format", "gen_ai.request.prompt_template", "gen_ai.request.tool_definitions",
	"gen_ai.response.text", "gen_ai.response.content", "gen_ai.response.output",
	"ai.prompt", "ai.response", "llm.prompts", "llm.completions", "llm.input_messages", "llm.output_messages",
	"traceloop.entity.input", "traceloop.entity.output",
	"input.value", "output.value", "exception.message", "exception.stacktrace",
}

// ValidateFeatureAttr forbids selecting well-known content, credentials, or
// request body attributes as the business label included in output reports.
func ValidateFeatureAttr(key string) error {
	if key == "" {
		return nil
	}
	if !validLen(key, 1, 128) || strings.ContainsAny(key, " \t\r\n") {
		return errors.New("expected a non-empty OTel attribute key of up to 128 characters")
	}
	key = strings.ToLower(key)
	for _, sensitiveKey := range sensitiveFeatureKeys {
		if key == sensitiveKey || strings.HasPrefix(key, sensitiveKey+".") {
			return errors.New("content and credential attributes cannot be used for feature attribution")
		}
	}
	return nil
}

func isInferenceSpan(attrs otlpAttributes) bool {
	if _, legacy := attrs["ashline.marker"]; legacy {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(attrs.firstString("gen_ai.operation.name"))) {
	case "chat", "generate_content", "text_completion", "realtime_inference":
		return true
	case "":
		// Older producers omit operation. Require a provider, model, and a
		// token attribute before treating such telemetry as inference.
		if attrs.firstString("gen_ai.provider.name", "gen_ai.system") == "" ||
			attrs.firstString("gen_ai.response.model", "gen_ai.request.model") == "" {
			return false
		}
		for _, key := range []string{"gen_ai.usage.input_tokens", "gen_ai.usage.output_tokens", "gen_ai.usage.prompt_tokens", "gen_ai.usage.completion_tokens"} {
			if _, present := attrs[key]; present {
				return true
			}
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
	case "gcp.gen_ai", "google_genai", "gemini":
		return "google"
	default:
		return p
	}
}

func buildEventFromOTLP(span otlpSpan, attrs, resourceAttrs otlpAttributes, featureAttr string) (Event, error) {
	ev := Event{
		Provider:        normalizeGenAIProvider(attrs.firstString("gen_ai.provider.name", "gen_ai.system")),
		Model:           attrs.firstString("gen_ai.response.model", "gen_ai.request.model"),
		AppID:           resourceAttrs.firstString("service.name"),
		Env:             resourceAttrs.stringValue(64, "deployment.environment.name", "deployment.environment"),
		Feature:         attrs.stringValue(128, featureAttr),
		ReasoningEffort: attrs.stringValue(32, "gen_ai.request.reasoning.level", "gen_ai.request.reasoning_effort"),
	}
	if ev.AppID == "" {
		ev.AppID = "unknown_service"
	}
	if !validLen(ev.AppID, 1, 128) || !validLen(ev.Model, 1, 128) ||
		!validLen(ev.Provider, 1, 64) || !providerPattern.MatchString(ev.Provider) {
		return ev, errors.New("missing or invalid inference metadata")
	}
	if span.TraceID == "" || span.SpanID == "" || !validLen(span.TraceID+":"+span.SpanID, 1, 128) {
		return ev, errors.New("missing or invalid inference span ID")
	}
	ev.EventID = strings.ToLower(span.TraceID) + ":" + strings.ToLower(span.SpanID)

	start, err := parseOTLPTimestamp(span.StartTime)
	if err != nil {
		return ev, err
	}
	end, err := parseOTLPTimestamp(span.EndTime)
	if err != nil {
		return ev, err
	}
	timestamp := end
	if timestamp <= 0 {
		timestamp = start
	}
	if timestamp <= 0 {
		return ev, errors.New("missing or invalid inference timestamp")
	}
	ev.TS = time.Unix(0, timestamp).UTC()
	if start > 0 && end >= start {
		latency := (end - start) / int64(time.Millisecond)
		ev.LatencyMS = &latency
	}

	if err := readUsage(attrs, &ev); err != nil {
		return ev, err
	}
	if err := readOutcome(attrs, span, &ev); err != nil {
		return ev, err
	}
	return ev, nil
}

func parseOTLPTimestamp(value []byte) (int64, error) {
	if len(value) == 0 || string(value) == "null" {
		return 0, nil
	}
	nanoseconds, err := parseOTLPInteger(value)
	if err != nil || nanoseconds < 0 {
		return 0, errors.New("invalid inference timestamp")
	}
	return nanoseconds, nil
}

func readUsage(attrs otlpAttributes, ev *Event) error {
	tokensIn, err := attrs.firstNonNegativeInt("gen_ai.usage.input_tokens", "gen_ai.usage.prompt_tokens")
	if err != nil {
		return err
	}
	tokensOut, err := attrs.firstNonNegativeInt("gen_ai.usage.output_tokens", "gen_ai.usage.completion_tokens")
	if err != nil {
		return err
	}
	if tokensIn == nil || tokensOut == nil {
		return errMissingUsage
	}
	ev.TokensIn = *tokensIn
	ev.TokensOut = *tokensOut
	if ev.TokensCached, err = attrs.firstNonNegativeInt("gen_ai.usage.cache_read.input_tokens"); err != nil {
		return err
	}
	if ev.TokensCacheWrite, err = attrs.firstNonNegativeInt("gen_ai.usage.cache_write.input_tokens", "gen_ai.usage.cache_creation.input_tokens"); err != nil {
		return err
	}
	ev.TokensReasoning, err = attrs.firstNonNegativeInt("gen_ai.usage.reasoning.output_tokens", "gen_ai.usage.reasoning_tokens")
	return err
}

func readOutcome(attrs otlpAttributes, span otlpSpan, ev *Event) error {
	var err error
	if ev.IsStream, err = attrs.optionalBool("gen_ai.request.stream"); err != nil {
		return err
	}
	statusCode, err := attrs.firstNonNegativeInt("http.response.status_code")
	if err != nil {
		return err
	}
	if statusCode != nil {
		if *statusCode > 599 {
			return errors.New("HTTP status code out of range")
		}
		code := int(*statusCode)
		ev.StatusCode = &code
	}
	if span.isError() || attrs.firstString("error.type") != "" || ev.StatusCode != nil && *ev.StatusCode >= 400 {
		outcome := "error"
		ev.OutcomeStatus = &outcome
	}
	return nil
}

func validLen(s string, minLen, maxLen int) bool {
	n := utf8.RuneCountInString(s)
	return n >= minLen && n <= maxLen
}
