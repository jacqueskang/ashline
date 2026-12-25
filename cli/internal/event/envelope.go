package event

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"time"
)

const maxEnvelopeDepth = 3

var (
	// Matches an RFC3339/RFC3339Nano timestamp prefix with optional K8s CRI
	// stream/flag tokens ("stdout F", "stderr F", "stdout P", "stderr P").
	criPrefixPattern    = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))\s+(stdout|stderr)\s+([FP])\s+(.*)$`)
	tsPrefixPattern     = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))\s+(\{.*)$`)
	ashlineMarkerNeedle = []byte(`"ashline"`)
	schemaVerNeedle     = []byte(`"schema_version"`)
	eventIDNeedle       = []byte(`"event_id"`)
	tokensInNeedle      = []byte(`"tokens_in"`)
	tokensOutNeedle     = []byte(`"tokens_out"`)
)

// LooksLikeAshline reports whether raw appears to be an Ashline usage event
// (even if malformed or containing forbidden extra fields), allowing callers
// to distinguish corrupted Ashline events from ordinary business log noise.
//
// It prefers the Ashline-exclusive "ashline" marker and falls back to a strict
// combination fingerprint for legacy v0.1.x events emitted without the marker.
func LooksLikeAshline(raw []byte) bool {
	if bytes.Contains(raw, ashlineMarkerNeedle) {
		return true
	}
	return bytes.Contains(raw, schemaVerNeedle) &&
		bytes.Contains(raw, eventIDNeedle) &&
		(bytes.Contains(raw, tokensInNeedle) || bytes.Contains(raw, tokensOutNeedle))
}

func isAshlineObject(env map[string]json.RawMessage) bool {
	if _, ok := env["ashline"]; ok {
		return true
	}
	_, hasSchema := env["schema_version"]
	_, hasEventID := env["event_id"]
	_, hasTokensIn := env["tokens_in"]
	_, hasTokensOut := env["tokens_out"]
	return hasSchema && hasEventID && (hasTokensIn || hasTokensOut)
}

// ExtractCandidates extracts zero or more inner JSON event byte slices from a
// raw log line, unwrapping common container and cloud log envelopes:
//  1. Raw single Ashline JSON object (fast path)
//  2. AWS Firehose concatenated JSON objects ({...}{...} with no newline)
//  3. K8s CRI ("<ts> stdout|stderr F <json>") and CloudWatch timestamp prefixes
//  4. CloudWatch Subscription batch envelopes ("messageType":"DATA_MESSAGE")
//  5. JSON log wrappers (Docker/Fluent Bit/CloudWatch/Vercel "log"/"message"/"msg"/"textPayload",
//     and GCP Cloud Logging object "jsonPayload")
//
// Zero-payload guarantees are never weakened here: every extracted candidate
// must still pass ParseLine with DisallowUnknownFields().
func ExtractCandidates(line []byte) ([][]byte, bool) {
	return extractCandidates(line, 0)
}

func extractCandidates(line []byte, depth int) ([][]byte, bool) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil, false
	}

	// 1. K8s CRI prefix (<ts> stdout|stderr F|P <rest>).
	if m := criPrefixPattern.FindSubmatch(trimmed); m != nil {
		if len(m[1]) > 0 {
			if _, err := time.Parse(time.RFC3339Nano, string(m[1])); err == nil {
				if bytes.Equal(m[3], []byte("P")) {
					// Partial CRI chunk; Ashline zero-payload events are well under 16 KiB.
					return nil, false
				}
				if depth >= maxEnvelopeDepth {
					return nil, LooksLikeAshline(m[4])
				}
				return extractCandidates(m[4], depth+1)
			}
		}
	}

	// 2. CloudWatch / text timestamp prefix (<ts> {<json>}).
	if trimmed[0] != '{' {
		if m := tsPrefixPattern.FindSubmatch(trimmed); m != nil {
			if _, err := time.Parse(time.RFC3339Nano, string(m[1])); err == nil {
				if depth >= maxEnvelopeDepth {
					return nil, LooksLikeAshline(m[2])
				}
				return extractCandidates(m[2], depth+1)
			}
		}
		return nil, LooksLikeAshline(trimmed)
	}

	// 3. Single JSON object or Firehose concatenated JSON objects ({...}{...}).
	objects, multi := splitConcatenatedJSON(trimmed)
	if multi && depth < maxEnvelopeDepth {
		var out [][]byte
		looksLike := false
		for _, obj := range objects {
			cands, l := extractCandidates(obj, depth+1)
			if l {
				looksLike = true
			}
			out = append(out, cands...)
		}
		return out, looksLike
	}

	// Single JSON object: inspect only known envelope keys.
	var env map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, LooksLikeAshline(trimmed)
	}

	// Fast path: Ashline event (carries "ashline" marker or legacy v0.1.x fingerprint).
	if isAshlineObject(env) {
		return [][]byte{trimmed}, true
	}

	if depth >= maxEnvelopeDepth {
		return nil, LooksLikeAshline(trimmed)
	}

	// CloudWatch Logs Subscription batch envelope.
	if msgTypeRaw, ok := env["messageType"]; ok {
		var msgType string
		if json.Unmarshal(msgTypeRaw, &msgType) == nil && msgType == "DATA_MESSAGE" {
			if eventsRaw, ok := env["logEvents"]; ok {
				var logEvents []struct {
					Message string `json:"message"`
				}
				if json.Unmarshal(eventsRaw, &logEvents) == nil {
					var out [][]byte
					looksLike := false
					for _, le := range logEvents {
						cands, l := extractCandidates([]byte(le.Message), depth+1)
						if l {
							looksLike = true
						}
						out = append(out, cands...)
					}
					return out, looksLike
				}
			}
		}
	}

	// GCP Cloud Logging structured payload object.
	if payloadRaw, ok := env["jsonPayload"]; ok {
		p := bytes.TrimSpace(payloadRaw)
		if len(p) > 0 && p[0] == '{' {
			return [][]byte{p}, LooksLikeAshline(p)
		}
	}

	// Azure Container Apps / Diagnostic Settings nested properties object.
	if propsRaw, ok := env["properties"]; ok {
		p := bytes.TrimSpace(propsRaw)
		if len(p) > 0 && p[0] == '{' {
			cands, l := extractCandidates(p, depth+1)
			if len(cands) > 0 || l {
				return cands, l
			}
		}
	}

	// String wrapper fields used by Docker, Fluent Bit, CloudWatch, Vercel,
	// GCP textPayload, and Azure Monitor / App Service / App Insights logs.
	for _, key := range []string{"log", "Log", "message", "Message", "msg", "textPayload", "resultDescription", "ResultDescription"} {
		rawVal, ok := env[key]
		if !ok {
			continue
		}
		trimmedVal := bytes.TrimSpace(rawVal)
		if len(trimmedVal) == 0 || trimmedVal[0] != '"' {
			continue
		}
		var inner string
		if err := json.Unmarshal(trimmedVal, &inner); err != nil {
			continue
		}
		cands, l := extractCandidates([]byte(inner), depth+1)
		if len(cands) > 0 || l {
			return cands, l
		}
	}

	return nil, false
}

// splitConcatenatedJSON splits lines containing multiple back-to-back JSON
// objects (e.g. AWS Kinesis Firehose output: {...}{...}) without newlines.
// Returns (objects, true) only when 2+ valid JSON objects are present.
func splitConcatenatedJSON(data []byte) ([][]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var objs [][]byte
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if err == io.EOF {
				break
			}
			return nil, false
		}
		t := bytes.TrimSpace(raw)
		if len(t) == 0 || t[0] != '{' {
			return nil, false
		}
		objs = append(objs, t)
	}
	if len(objs) < 2 {
		return nil, false
	}
	return objs, true
}
