// Package analyze aggregates validated Ashline usage events into cost
// attribution summaries.
package analyze

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/pricing"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
)

// UnattributedFeature is the synthetic bucket name for events without a feature tag.
const UnattributedFeature = "(unattributed)"

// UnsetDimension is the synthetic bucket name for optional grouping dimensions
// (such as team or env) when absent on an event.
const UnsetDimension = "(unset)"

// GroupBy selects the attribution grouping dimension(s).
type GroupBy string

const (
	GroupByFeature      GroupBy = "feature"
	GroupByModel        GroupBy = "model"
	GroupByFeatureModel GroupBy = "feature,model"
	GroupByAppModel     GroupBy = "app_id,model"
)

var validDimensions = map[string]struct{}{
	"feature": {},
	"model":   {},
	"app_id":  {},
	"team":    {},
	"env":     {},
}

// ParseGroupBy validates and parses the --by flag value (any unique
// comma-separated subset of feature, model, app_id, team, env).
func ParseGroupBy(s string) (GroupBy, error) {
	parts := strings.Split(s, ",")
	if len(parts) == 0 || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("invalid --by value %q (must be one or more of feature, model, app_id, team, env)", s)
	}
	seen := make(map[string]struct{}, len(parts))
	dims := make([]string, 0, len(parts))
	for _, raw := range parts {
		d := strings.TrimSpace(raw)
		if _, ok := validDimensions[d]; !ok {
			return "", fmt.Errorf("invalid --by value %q (must be one or more of feature, model, app_id, team, env)", s)
		}
		if _, dup := seen[d]; dup {
			return "", fmt.Errorf("duplicate dimension %q in --by %q", d, s)
		}
		seen[d] = struct{}{}
		dims = append(dims, d)
	}
	return GroupBy(strings.Join(dims, ",")), nil
}

// Dimensions returns the ordered grouping dimensions selected by g.
func (g GroupBy) Dimensions() []string {
	if g == "" {
		return []string{"feature"}
	}
	parts := strings.Split(string(g), ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if d := strings.TrimSpace(p); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// Row represents one aggregated attribution bucket.
type Row struct {
	Feature       string   `json:"feature,omitempty"`
	Model         string   `json:"model,omitempty"`
	Provider      string   `json:"provider,omitempty"`
	AppID         string   `json:"app_id,omitempty"`
	Team          string   `json:"team,omitempty"`
	Env           string   `json:"env,omitempty"`
	Calls         int64    `json:"calls"`
	TokensIn      int64    `json:"tokens_in"`
	TokensOut     int64    `json:"tokens_out"`
	TokensCached  int64    `json:"tokens_cached"`
	CachedPct     float64  `json:"cached_pct"`
	EstCostUSD    *float64 `json:"est_cost_usd"`
	SharePct      *float64 `json:"share_pct"`
	Priced        bool     `json:"priced"`
	UnpricedCalls int64    `json:"unpriced_calls"`
}

// Totals holds global summary totals across all valid events.
type Totals struct {
	Calls         int64    `json:"calls"`
	TokensIn      int64    `json:"tokens_in"`
	TokensOut     int64    `json:"tokens_out"`
	TokensCached  int64    `json:"tokens_cached"`
	CachedPct     float64  `json:"cached_pct"`
	EstCostUSD    *float64 `json:"est_cost_usd"`
	PricedCalls   int64    `json:"priced_calls"`
	UnpricedCalls int64    `json:"unpriced_calls"`
	Errors        int64    `json:"errors"`
	Timeouts      int64    `json:"timeouts"`
	Cancelled     int64    `json:"cancelled"`
}

// UnattributedSummary summarizes events missing the feature tag.
type UnattributedSummary struct {
	Calls      int64    `json:"calls"`
	CallPct    float64  `json:"call_pct"`
	EstCostUSD *float64 `json:"est_cost_usd"`
	CostPct    *float64 `json:"cost_pct"`
	Priced     bool     `json:"priced"`
}

// Report is the complete deterministic analysis output.
type Report struct {
	Source            string                     `json:"source"`
	GroupBy           GroupBy                    `json:"grouped_by"`
	Currency          string                     `json:"currency"`
	Intel             *intel.Info                `json:"intel,omitempty"`
	TimeStart         *time.Time                 `json:"time_start,omitempty"`
	TimeEnd           *time.Time                 `json:"time_end,omitempty"`
	Rows              []Row                      `json:"rows"`
	Totals            Totals                     `json:"totals"`
	Unattributed      UnattributedSummary        `json:"unattributed"`
	SkippedLines      int                        `json:"skipped_lines"`
	IgnoredLines      int                        `json:"ignored_lines,omitempty"`
	DuplicatesSkipped int                        `json:"duplicates_skipped,omitempty"`
	UnpricedModels    []string                   `json:"unpriced_models"`
	Recommendations   []recommend.Recommendation `json:"recommendations"`
}

type groupKey struct {
	feature  string
	model    string
	provider string
	appID    string
	team     string
	env      string
}

type groupAcc struct {
	key           groupKey
	calls         int64
	tokensIn      int64
	tokensOut     int64
	tokensCached  int64
	effectiveIn   int64 // clamped cached tokens for cached_pct
	estCost       float64
	pricedCalls   int64
	unpricedCalls int64
}

// Accumulator incrementally aggregates validated Ashline usage events in
// O(groups) memory and builds a deterministic Report on Build.
type Accumulator struct {
	source      string
	groupBy     GroupBy
	dims        map[string]bool
	pack        *intel.Pack
	intelSource intel.Source
	recAcc      *recommend.Accumulator

	buckets             map[groupKey]*groupAcc
	unpricedSet         map[string]struct{}
	totals              Totals
	totalCost           float64
	totalEffectiveCache int64
	unattrCalls         int64
	unattrCost          float64
	unattrPriced        int64
	unattrUnpriced      int64
	hasEvents           bool
	minTS               time.Time
	maxTS               time.Time

	skippedLines      int
	ignoredLines      int
	duplicatesSkipped int
}

// NewAccumulator creates a streaming cost attribution accumulator.
func NewAccumulator(source string, groupBy GroupBy, pack *intel.Pack, intelSource intel.Source) *Accumulator {
	return NewAccumulatorWithOptions(source, groupBy, pack, intelSource, recommend.Options{})
}

// NewAccumulatorWithOptions creates an attribution accumulator with recommendation options.
func NewAccumulatorWithOptions(source string, groupBy GroupBy, pack *intel.Pack, intelSource intel.Source, recommendationOptions recommend.Options) *Accumulator {
	if pack == nil {
		pack = intel.Embedded()
		intelSource = intel.SourceEmbedded
	}
	dims := make(map[string]bool)
	for _, d := range groupBy.Dimensions() {
		dims[d] = true
	}
	return &Accumulator{
		source:      source,
		groupBy:     groupBy,
		dims:        dims,
		pack:        pack,
		intelSource: intelSource,
		recAcc:      recommend.NewAccumulatorWithOptions(pack, recommendationOptions),
		buckets:     make(map[groupKey]*groupAcc),
		unpricedSet: make(map[string]struct{}),
	}
}

// SetScanStats records non-event line counts gathered during streaming ingest.
func (a *Accumulator) SetScanStats(skipped, ignored, duplicates int) {
	a.skippedLines = skipped
	a.ignoredLines = ignored
	a.duplicatesSkipped = duplicates
}

// Add folds a single event into attribution buckets and recommendation stats.
func (a *Accumulator) Add(ev event.Event) {
	if !a.hasEvents || ev.TS.Before(a.minTS) {
		a.minTS = ev.TS
	}
	if !a.hasEvents || ev.TS.After(a.maxTS) {
		a.maxTS = ev.TS
	}
	a.hasEvents = true

	feature := UnattributedFeature
	isUnattr := true
	if ev.Feature != nil && *ev.Feature != "" {
		feature = *ev.Feature
		isUnattr = false
	}

	var key groupKey
	if a.dims["feature"] {
		key.feature = feature
	}
	if a.dims["model"] {
		key.model = ev.Model
		key.provider = ev.Provider
	}
	if a.dims["app_id"] {
		key.appID = ev.AppID
	}
	if a.dims["team"] {
		key.team = optDim(ev.Team)
	}
	if a.dims["env"] {
		key.env = optDim(ev.Env)
	}

	acc, ok := a.buckets[key]
	if !ok {
		acc = &groupAcc{key: key}
		a.buckets[key] = acc
	}

	var cached int64
	if ev.TokensCached != nil {
		cached = *ev.TokensCached
	}
	var cacheWrite int64
	if ev.TokensCacheWrite != nil {
		cacheWrite = *ev.TokensCacheWrite
	}
	effectiveCached := cached
	if effectiveCached > ev.TokensIn {
		effectiveCached = ev.TokensIn
	}

	cost, priced := pricing.EstimateCostByProviderWithPackDetailed(a.pack, ev.Provider, ev.Model, ev.TokensIn, ev.TokensOut, cached, cacheWrite)
	if !priced {
		a.unpricedSet[ev.Model] = struct{}{}
	}

	acc.calls++
	acc.tokensIn += ev.TokensIn
	acc.tokensOut += ev.TokensOut
	acc.tokensCached += cached
	acc.effectiveIn += effectiveCached
	if priced {
		acc.estCost += cost
		acc.pricedCalls++
	} else {
		acc.unpricedCalls++
	}

	a.totals.Calls++
	a.totals.TokensIn += ev.TokensIn
	a.totals.TokensOut += ev.TokensOut
	a.totals.TokensCached += cached
	a.totalEffectiveCache += effectiveCached
	if priced {
		a.totalCost += cost
		a.totals.PricedCalls++
	} else {
		a.totals.UnpricedCalls++
	}

	if ev.OutcomeStatus != nil {
		switch *ev.OutcomeStatus {
		case "error":
			a.totals.Errors++
		case "timeout":
			a.totals.Timeouts++
		case "cancelled":
			a.totals.Cancelled++
		}
	}

	if isUnattr {
		a.unattrCalls++
		if priced {
			a.unattrCost += cost
			a.unattrPriced++
		} else {
			a.unattrUnpriced++
		}
	}

	a.recAcc.Add(ev)
}

// Build finalizes and returns the deterministic attribution Report.
func (a *Accumulator) Build() Report {
	info := a.pack.Info(a.intelSource)
	report := Report{
		Source:            a.source,
		GroupBy:           a.groupBy,
		Currency:          a.pack.Currency,
		Intel:             &info,
		Rows:              []Row{},
		Totals:            a.totals,
		SkippedLines:      a.skippedLines,
		IgnoredLines:      a.ignoredLines,
		DuplicatesSkipped: a.duplicatesSkipped,
		UnpricedModels:    []string{},
		Recommendations:   []recommend.Recommendation{},
	}

	if !a.hasEvents {
		return report
	}

	minTS, maxTS := a.minTS, a.maxTS
	report.TimeStart = &minTS
	report.TimeEnd = &maxTS
	report.Totals.CachedPct = pct(a.totalEffectiveCache, report.Totals.TokensIn)
	if report.Totals.PricedCalls > 0 {
		tc := a.totalCost
		report.Totals.EstCostUSD = &tc
	}

	for m := range a.unpricedSet {
		report.UnpricedModels = append(report.UnpricedModels, m)
	}
	sort.Strings(report.UnpricedModels)

	report.Unattributed.Calls = a.unattrCalls
	report.Unattributed.CallPct = pct(a.unattrCalls, report.Totals.Calls)
	report.Unattributed.Priced = a.unattrUnpriced == 0
	if a.unattrUnpriced == 0 && (a.unattrCalls == 0 || a.unattrPriced > 0) {
		uc := a.unattrCost
		report.Unattributed.EstCostUSD = &uc
		if report.Totals.UnpricedCalls == 0 && a.totalCost > 0 {
			cp := (a.unattrCost / a.totalCost) * 100
			report.Unattributed.CostPct = &cp
		}
	}

	rows := make([]Row, 0, len(a.buckets))
	for _, acc := range a.buckets {
		r := Row{
			Feature:       acc.key.feature,
			Model:         acc.key.model,
			Provider:      acc.key.provider,
			AppID:         acc.key.appID,
			Team:          acc.key.team,
			Env:           acc.key.env,
			Calls:         acc.calls,
			TokensIn:      acc.tokensIn,
			TokensOut:     acc.tokensOut,
			TokensCached:  acc.tokensCached,
			CachedPct:     pct(acc.effectiveIn, acc.tokensIn),
			Priced:        acc.unpricedCalls == 0,
			UnpricedCalls: acc.unpricedCalls,
		}
		if r.Priced {
			c := acc.estCost
			r.EstCostUSD = &c
			if a.totalCost > 0 && report.Totals.UnpricedCalls == 0 {
				sp := (acc.estCost / a.totalCost) * 100
				r.SharePct = &sp
			}
		}
		rows = append(rows, r)
	}

	sort.Slice(rows, func(i, j int) bool {
		x, y := rows[i], rows[j]
		if x.Priced != y.Priced {
			return x.Priced
		}
		if x.Priced && y.Priced && *x.EstCostUSD != *y.EstCostUSD {
			return *x.EstCostUSD > *y.EstCostUSD
		}
		if x.Calls != y.Calls {
			return x.Calls > y.Calls
		}
		if x.AppID != y.AppID {
			return x.AppID < y.AppID
		}
		if x.Team != y.Team {
			return x.Team < y.Team
		}
		if x.Env != y.Env {
			return x.Env < y.Env
		}
		if x.Feature != y.Feature {
			return x.Feature < y.Feature
		}
		if x.Model != y.Model {
			return x.Model < y.Model
		}
		return x.Provider < y.Provider
	})

	report.Rows = rows
	report.Recommendations = a.recAcc.Build()
	return report
}

// Run aggregates events using the embedded model intelligence pack.
func Run(source string, events []event.Event, skippedLines int, groupBy GroupBy) Report {
	return RunWithIntel(source, events, skippedLines, groupBy, intel.Embedded(), intel.SourceEmbedded)
}

// RunWithIntel aggregates events according to groupBy using the supplied model
// intelligence pack and evaluates deterministic Tier 1 / Tier 2 recommendations.
func RunWithIntel(
	source string,
	events []event.Event,
	skippedLines int,
	groupBy GroupBy,
	pack *intel.Pack,
	intelSource intel.Source,
) Report {
	acc := NewAccumulator(source, groupBy, pack, intelSource)
	acc.SetScanStats(skippedLines, 0, 0)
	for _, ev := range events {
		acc.Add(ev)
	}
	return acc.Build()
}

func optDim(s *string) string {
	if s == nil || *s == "" {
		return UnsetDimension
	}
	return *s
}

func pct(num, denom int64) float64 {
	if denom <= 0 {
		return 0
	}
	p := (float64(num) / float64(denom)) * 100
	if p > 100 {
		return 100
	}
	return p
}
