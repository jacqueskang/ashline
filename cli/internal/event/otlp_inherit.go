package event

import "strings"

type traceSpanKey struct {
	service string
	traceID string
	spanID  string
}

type spanAttribution struct {
	parent   string
	model    string
	provider string
	otherOp  bool
	usage    *tokenTotals
}

type tokenTotals struct {
	input  int64
	output int64
}

type pendingUsage struct {
	key           traceSpanKey
	event         Event
	inferenceOp   bool
	distinctModel bool
}

type spanInheritance struct {
	providerFallback string
	spans            map[traceSpanKey]spanAttribution
	pending          []pendingUsage
	withoutUsage     map[traceSpanKey]int
}

func (h *spanInheritance) observe(s *Scanner, span otlpSpan, attrs, resource otlpAttributes, service string) bool {
	if _, legacy := attrs("ashline.marker"); legacy {
		return false
	}
	if !validLen(span.TraceID, 1, 96) || !validLen(span.SpanID, 1, 32) || len(service) > 128 {
		return false
	}
	key := traceSpanKey{service, strings.ToLower(span.TraceID), strings.ToLower(span.SpanID)}
	op := inferenceOperation(attrs)
	inference := isInferenceOperation(op)
	model := attrs.firstString("gen_ai.response.model", "gen_ai.request.model")
	provider := normalizeGenAIProvider(attrs.firstString("gen_ai.provider.name", "gen_ai.system"))
	node := h.spans[key]
	if validLen(span.ParentID, 1, 32) {
		node.parent = strings.ToLower(span.ParentID)
	}
	if name := attrs.firstString("gen_ai.response.model", "gen_ai.request.model", "model"); validLen(name, 1, 128) {
		node.model = name
	}
	if ValidProviderID(provider) {
		node.provider = provider
	}
	node.otherOp = node.otherOp || (op != "" && !inference)
	h.spans[key] = node

	hasAttribution := validLen(model, 1, 128) && ValidProviderID(provider)
	if node.otherOp {
		s.stats.IgnoredLines++
		return true
	}
	if !hasGenAITokenUsage(attrs) {
		if inference && hasAttribution {
			// It may supply attribution to a usage span arriving later.
			if h.withoutUsage == nil {
				h.withoutUsage = make(map[traceSpanKey]int)
			}
			h.withoutUsage[key]++
		} else {
			s.stats.IgnoredLines++
		}
		return true
	}
	if hasAttribution {
		if ev, ok := s.convertSpan(span, attrs, resource); ok {
			node.usage = &tokenTotals{ev.TokensIn, ev.TokensOut}
			h.spans[key] = node
		}
		return true
	}

	ev, err := buildOTLPUsageEvent(span, attrs, resource)
	if err != nil {
		s.recordInvalidSpan(err)
		return true
	}
	s.usageSpans++
	h.pending = append(h.pending, pendingUsage{key, ev, inference, node.model != ""})
	return true
}

func (h *spanInheritance) finish(s *Scanner) {
	for i := range h.pending {
		usage := &h.pending[i]
		node := h.spans[usage.key]
		ev := &usage.event
		ev.Model, ev.Provider = node.model, node.provider
		var metadataSources []traceSpanKey
		h.visitParents(usage.key, func(key traceSpanKey, parent spanAttribution) bool {
			if conflictsWith(parent, *ev) {
				return false
			}
			if (ev.Model == "" && parent.model != "") || (ev.Provider == "" && parent.provider != "") {
				if h.withoutUsage[key] > 0 {
					metadataSources = append(metadataSources, key)
				}
			}
			if ev.Model == "" {
				ev.Model = parent.model
			}
			if ev.Provider == "" {
				ev.Provider = parent.provider
			}
			return ev.Model == "" || ev.Provider == ""
		})
		if ev.Provider == "" && h.providerFallback != "" {
			ev.Provider = h.providerFallback
			ev.UsedProviderFallback = true
		}
		if ev.Model == "" {
			s.stats.MissingModelSpans++
		}
		if ev.Provider == "" {
			s.stats.MissingProviderSpans++
		}
		if ev.Model == "" || ev.Provider == "" {
			s.stats.SkippedLines++
			continue
		}
		for _, key := range metadataSources {
			s.stats.IgnoredLines += h.withoutUsage[key]
			delete(h.withoutUsage, key)
		}
	}
	for _, count := range h.withoutUsage {
		s.stats.SkippedLines += count
		s.stats.MissingUsageSpans += count
	}
	clear(h.withoutUsage)
	for _, usage := range h.pending {
		ev := usage.event
		if ev.Model != "" && ev.Provider != "" {
			node := h.spans[usage.key]
			node.model, node.provider = ev.Model, ev.Provider
			node.usage = &tokenTotals{ev.TokensIn, ev.TokensOut}
			h.spans[usage.key] = node
		}
	}
	for _, usage := range h.pending {
		ev := usage.event
		if ev.Model == "" || ev.Provider == "" {
			continue
		}
		if !usage.inferenceOp && !usage.distinctModel && h.coveredByAncestor(usage.key, ev) {
			s.stats.IgnoredLines++
			continue
		}
		s.emitEvent(ev)
	}
	clear(h.spans)
	h.pending = nil
}

func (h *spanInheritance) coveredByAncestor(key traceSpanKey, ev Event) bool {
	covered := false
	h.visitParents(key, func(_ traceSpanKey, parent spanAttribution) bool {
		if conflictsWith(parent, ev) {
			return false
		}
		covered = parent.usage != nil && parent.provider == ev.Provider &&
			parent.usage.input == ev.TokensIn && parent.usage.output == ev.TokensOut
		return !covered
	})
	return covered
}

func conflictsWith(parent spanAttribution, ev Event) bool {
	return (ev.Model != "" && parent.model != "" && !strings.EqualFold(ev.Model, parent.model)) ||
		(ev.Provider != "" && parent.provider != "" && ev.Provider != parent.provider)
}

func (h *spanInheritance) visitParents(key traceSpanKey, visit func(traceSpanKey, spanAttribution) bool) {
	seen := map[string]struct{}{key.spanID: {}}
	for {
		key.spanID = h.spans[key].parent
		if _, duplicate := seen[key.spanID]; duplicate {
			return
		}
		node, exists := h.spans[key]
		if !exists || node.otherOp || !visit(key, node) {
			return
		}
		seen[key.spanID] = struct{}{}
	}
}
