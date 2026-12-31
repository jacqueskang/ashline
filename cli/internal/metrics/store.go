// Package metrics aggregates OTLP GenAI usage events in bounded memory and
// renders Prometheus text exposition output without any external database.
package metrics

import (
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/pricing"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
)

const (
	// DefaultWindow is the rolling recommendation evaluation window.
	DefaultWindow = 24 * time.Hour
	// DefaultMaxSeries caps distinct (service, agent, model, provider) series.
	DefaultMaxSeries = 5000

	overflowLabel = "other"
	monthDuration = 30 * 24 * time.Hour
)

// Config configures a stateless metrics Store.
type Config struct {
	Window           time.Duration
	MaxSeries        int
	RecommendOptions recommend.Options
	Now              func() time.Time
}

type seriesKey struct {
	service  string
	agent    string
	model    string
	provider string
}

type seriesCounters struct {
	callsOK         uint64
	callsError      uint64
	costUSD         float64
	tokensInput     uint64 // uncached input tokens
	tokensCached    uint64
	tokensOutput    uint64
	tokensReasoning uint64
}

// Store maintains monotonic spend/token counters and fixed rolling hourly
// recommendation buckets in bounded memory.
type Store struct {
	mu            sync.Mutex
	pack          *intel.Pack
	window        time.Duration
	windowHours   int64
	maxSeries     int
	recOpts       recommend.Options
	now           func() time.Time
	series        map[seriesKey]*seriesCounters
	buckets       map[int64]*recommend.Accumulator
	overflowTotal uint64
}

// NewStore creates a Store initialized with the given intel pack and config.
func NewStore(pack *intel.Pack, cfg Config) *Store {
	if pack == nil {
		pack = intel.Embedded()
	}
	window := cfg.Window
	if window <= 0 {
		window = DefaultWindow
	}
	windowHours := max(int64(window/time.Hour), 1)
	maxSeries := cfg.MaxSeries
	if maxSeries <= 0 {
		maxSeries = DefaultMaxSeries
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Store{
		pack:        pack,
		window:      time.Duration(windowHours) * time.Hour,
		windowHours: windowHours,
		maxSeries:   maxSeries,
		recOpts:     cfg.RecommendOptions,
		now:         nowFn,
		series:      make(map[seriesKey]*seriesCounters),
		buckets:     make(map[int64]*recommend.Accumulator),
	}
}

// SetPack atomically replaces the intel pack used for subsequent pricing and
// recommendation evaluations.
func (s *Store) SetPack(pack *intel.Pack) {
	if pack == nil {
		return
	}
	s.mu.Lock()
	s.pack = pack
	s.mu.Unlock()
}

// Record folds a single GenAI usage event into monotonic counters and the
// current hourly recommendation bucket, then discards the raw event.
func (s *Store) Record(ev event.Event) {
	service := strings.TrimSpace(ev.AppID)
	agent := ""
	if ev.Agent != nil {
		agent = strings.TrimSpace(*ev.Agent)
	}
	model := strings.TrimSpace(ev.Model)
	provider := strings.TrimSpace(ev.Provider)

	s.mu.Lock()
	defer s.mu.Unlock()

	key := seriesKey{service: service, agent: agent, model: model, provider: provider}
	c, ok := s.series[key]
	if !ok {
		if len(s.series) >= s.maxSeries {
			s.overflowTotal++
			key = seriesKey{service: overflowLabel, agent: "", model: overflowLabel, provider: overflowLabel}
			c, ok = s.series[key]
			if !ok {
				c = &seriesCounters{}
				s.series[key] = c
			}
		} else {
			c = &seriesCounters{}
			s.series[key] = c
		}
	}

	if ev.OutcomeStatus != nil && !strings.EqualFold(strings.TrimSpace(*ev.OutcomeStatus), "success") && strings.TrimSpace(*ev.OutcomeStatus) != "" {
		c.callsError++
	} else {
		c.callsOK++
	}

	tokensIn := max(ev.TokensIn, 0)
	tokensOut := max(ev.TokensOut, 0)
	var cached int64
	if ev.TokensCached != nil && *ev.TokensCached > 0 {
		cached = min(*ev.TokensCached, tokensIn)
	}
	var cacheWrite int64
	if ev.TokensCacheWrite != nil && *ev.TokensCacheWrite > 0 {
		cacheWrite = min(*ev.TokensCacheWrite, tokensIn-cached)
	}
	c.tokensInput += uint64(tokensIn - cached)
	c.tokensCached += uint64(cached)
	c.tokensOutput += uint64(tokensOut)
	if ev.TokensReasoning != nil && *ev.TokensReasoning > 0 {
		c.tokensReasoning += uint64(*ev.TokensReasoning)
	}

	if cost, priced := pricing.EstimateCostByProviderWithPackDetailed(
		s.pack, provider, model, tokensIn, tokensOut, cached, cacheWrite,
	); priced {
		c.costUSD += cost
	}

	// Skip recommendation bucketing for overflowed cardinality keys to keep
	// memory strictly bounded.
	if key.model == overflowLabel && key.provider == overflowLabel {
		return
	}

	nowHour := s.now().UTC().Unix() / 3600
	s.pruneLocked(nowHour)
	acc, ok := s.buckets[nowHour]
	if !ok {
		acc = recommend.NewAccumulatorWithOptions(s.pack, s.recOpts)
		s.buckets[nowHour] = acc
	}
	acc.AddAttributed(ev, recommend.Attribution{AppID: service, Agent: agent})
}

func (s *Store) pruneLocked(nowHour int64) {
	cutoff := nowHour - s.windowHours + 1
	for hour := range s.buckets {
		if hour < cutoff {
			delete(s.buckets, hour)
		}
	}
}

type recRow struct {
	service  string
	agent    string
	model    string
	provider string
	rule     string
	target   string
	tier     string
	savings  float64
}

// WritePrometheus writes all current metrics in Prometheus text format 0.0.4.
func (s *Store) WritePrometheus(w io.Writer) error {
	s.mu.Lock()
	pack := s.pack
	nowHour := s.now().UTC().Unix() / 3600
	s.pruneLocked(nowHour)

	keys := make([]seriesKey, 0, len(s.series))
	snapshot := make(map[seriesKey]seriesCounters, len(s.series))
	for k, c := range s.series {
		keys = append(keys, k)
		snapshot[k] = *c
	}
	overflow := s.overflowTotal

	merged := recommend.NewAccumulatorWithOptions(pack, s.recOpts)
	for _, acc := range s.buckets {
		merged.Merge(acc)
	}
	recs := merged.Build()
	s.mu.Unlock()

	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.service != b.service {
			return a.service < b.service
		}
		if a.agent != b.agent {
			return a.agent < b.agent
		}
		if a.model != b.model {
			return a.model < b.model
		}
		return a.provider < b.provider
	})

	var b strings.Builder

	// Calls
	b.WriteString("# HELP ashline_genai_calls_total Total observed GenAI inference calls.\n")
	b.WriteString("# TYPE ashline_genai_calls_total counter\n")
	for _, k := range keys {
		c := snapshot[k]
		if c.callsOK > 0 {
			writeMetric(&b, "ashline_genai_calls_total",
				[]label{
					{"service", k.service},
					{"agent", k.agent},
					{"model", k.model},
					{"provider", k.provider},
					{"status", "ok"},
				},
				strconv.FormatUint(c.callsOK, 10))
		}
		if c.callsError > 0 {
			writeMetric(&b, "ashline_genai_calls_total",
				[]label{
					{"service", k.service},
					{"agent", k.agent},
					{"model", k.model},
					{"provider", k.provider},
					{"status", "error"},
				},
				strconv.FormatUint(c.callsError, 10))
		}
	}

	// Cost
	b.WriteString("# HELP ashline_genai_cost_usd_total Estimated GenAI spend in USD.\n")
	b.WriteString("# TYPE ashline_genai_cost_usd_total counter\n")
	for _, k := range keys {
		c := snapshot[k]
		writeMetric(&b, "ashline_genai_cost_usd_total",
			[]label{
				{"service", k.service},
				{"agent", k.agent},
				{"model", k.model},
				{"provider", k.provider},
			},
			strconv.FormatFloat(c.costUSD, 'f', 6, 64))
	}

	// Tokens
	b.WriteString("# HELP ashline_genai_tokens_total Total observed GenAI tokens by type.\n")
	b.WriteString("# TYPE ashline_genai_tokens_total counter\n")
	for _, k := range keys {
		c := snapshot[k]
		base := []label{
			{"service", k.service},
			{"agent", k.agent},
			{"model", k.model},
			{"provider", k.provider},
		}
		for _, tok := range []struct {
			kind  string
			value uint64
		}{
			{"input", c.tokensInput},
			{"cached", c.tokensCached},
			{"output", c.tokensOutput},
			{"reasoning", c.tokensReasoning},
		} {
			if tok.value == 0 {
				continue
			}
			labels := append(append([]label(nil), base...), label{"type", tok.kind})
			writeMetric(&b, "ashline_genai_tokens_total", labels, strconv.FormatUint(tok.value, 10))
		}
	}

	// Recommendations scaled to 30 days from rolling window.
	scale := float64(monthDuration) / float64(s.window)
	var rows []recRow
	for _, r := range recs {
		if r.EstSavingsUSD == nil || *r.EstSavingsUSD <= 0 {
			continue
		}
		rows = append(rows, recRow{
			service:  r.Attribution.AppID,
			agent:    r.Attribution.Agent,
			model:    r.Model,
			provider: r.Provider,
			rule:     r.RuleCode,
			target:   recommend.TargetFromTitle(r.Title),
			tier:     strconv.Itoa(r.Tier),
			savings:  *r.EstSavingsUSD * scale,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.savings != b.savings {
			return a.savings > b.savings
		}
		if a.service != b.service {
			return a.service < b.service
		}
		if a.model != b.model {
			return a.model < b.model
		}
		return a.rule < b.rule
	})

	b.WriteString("# HELP ashline_recommendation_monthly_savings_usd Estimated monthly savings USD from rolling window.\n")
	b.WriteString("# TYPE ashline_recommendation_monthly_savings_usd gauge\n")
	for _, r := range rows {
		writeMetric(&b, "ashline_recommendation_monthly_savings_usd",
			[]label{
				{"service", r.service},
				{"agent", r.agent},
				{"model", r.model},
				{"provider", r.provider},
				{"rule", r.rule},
				{"target", r.target},
				{"tier", r.tier},
			},
			strconv.FormatFloat(r.savings, 'f', 4, 64))
	}

	// Intel pack info
	b.WriteString("# HELP ashline_intel_pack_info Loaded model intelligence pack version.\n")
	b.WriteString("# TYPE ashline_intel_pack_info gauge\n")
	writeMetric(&b, "ashline_intel_pack_info", []label{{"pack_version", pack.PackVersion}}, "1")

	// Cardinality overflow counter
	b.WriteString("# HELP ashline_series_overflow_total New distinct series folded into other due to max-series cap.\n")
	b.WriteString("# TYPE ashline_series_overflow_total counter\n")
	b.WriteString("ashline_series_overflow_total ")
	b.WriteString(strconv.FormatUint(overflow, 10))
	b.WriteByte('\n')

	_, err := io.WriteString(w, b.String())
	return err
}

type label struct {
	name  string
	value string
}

func writeMetric(b *strings.Builder, name string, labels []label, value string) {
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(l.name)
			b.WriteString(`="`)
			writeEscapedLabel(b, l.value)
			b.WriteByte('"')
		}
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(value)
	b.WriteByte('\n')
}

func writeEscapedLabel(b *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(s[i])
		}
	}
}
