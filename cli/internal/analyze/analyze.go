// Package analyze aggregates validated Ashline usage events into cost
// attribution summaries.
package analyze

import (
	"fmt"
	"sort"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/pricing"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
)

// UnattributedFeature is the synthetic bucket name for events without a feature tag.
const UnattributedFeature = "(unattributed)"

// GroupBy selects the attribution grouping dimension(s).
type GroupBy string

const (
	GroupByFeature      GroupBy = "feature"
	GroupByModel        GroupBy = "model"
	GroupByFeatureModel GroupBy = "feature,model"
)

// ParseGroupBy validates and parses the --by flag value.
func ParseGroupBy(s string) (GroupBy, error) {
	switch GroupBy(s) {
	case GroupByFeature, GroupByModel, GroupByFeatureModel:
		return GroupBy(s), nil
	default:
		return "", fmt.Errorf("invalid --by value %q (must be feature, model, or feature,model)", s)
	}
}

// Row represents one aggregated attribution bucket.
type Row struct {
	Feature       string   `json:"feature,omitempty"`
	Model         string   `json:"model,omitempty"`
	Provider      string   `json:"provider,omitempty"`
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
	Source          string                     `json:"source"`
	GroupBy         GroupBy                    `json:"grouped_by"`
	Currency        string                     `json:"currency"`
	Intel           *intel.Info                `json:"intel,omitempty"`
	TimeStart       *time.Time                 `json:"time_start,omitempty"`
	TimeEnd         *time.Time                 `json:"time_end,omitempty"`
	Rows            []Row                      `json:"rows"`
	Totals          Totals                     `json:"totals"`
	Unattributed    UnattributedSummary        `json:"unattributed"`
	SkippedLines    int                        `json:"skipped_lines"`
	UnpricedModels  []string                   `json:"unpriced_models"`
	Recommendations []recommend.Recommendation `json:"recommendations"`
}

type groupKey struct {
	feature  string
	model    string
	provider string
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
	if pack == nil {
		pack = intel.Embedded()
		intelSource = intel.SourceEmbedded
	}
	info := pack.Info(intelSource)

	report := Report{
		Source:          source,
		GroupBy:         groupBy,
		Currency:        pack.Currency,
		Intel:           &info,
		Rows:            []Row{},
		SkippedLines:    skippedLines,
		UnpricedModels:  []string{},
		Recommendations: []recommend.Recommendation{},
	}

	if len(events) == 0 {
		return report
	}

	buckets := make(map[groupKey]*groupAcc)
	unpricedSet := make(map[string]struct{})

	var (
		totalCost           float64
		totalEffectiveCache int64
		unattrCalls         int64
		unattrCost          float64
		unattrPriced        int64
		unattrUnpriced      int64
		minTS               time.Time
		maxTS               time.Time
	)

	for i, ev := range events {
		if i == 0 || ev.TS.Before(minTS) {
			minTS = ev.TS
		}
		if i == 0 || ev.TS.After(maxTS) {
			maxTS = ev.TS
		}

		feature := UnattributedFeature
		isUnattr := true
		if ev.Feature != nil && *ev.Feature != "" {
			feature = *ev.Feature
			isUnattr = false
		}

		var key groupKey
		switch groupBy {
		case GroupByFeature:
			key = groupKey{feature: feature}
		case GroupByModel:
			key = groupKey{model: ev.Model, provider: ev.Provider}
		case GroupByFeatureModel:
			key = groupKey{feature: feature, model: ev.Model, provider: ev.Provider}
		}

		acc, ok := buckets[key]
		if !ok {
			acc = &groupAcc{key: key}
			buckets[key] = acc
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

		cost, priced := pricing.EstimateCostWithPackDetailed(pack, ev.Model, ev.TokensIn, ev.TokensOut, cached, cacheWrite)
		if !priced {
			unpricedSet[ev.Model] = struct{}{}
		}

		// Update group accumulator.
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

		// Update global totals.
		report.Totals.Calls++
		report.Totals.TokensIn += ev.TokensIn
		report.Totals.TokensOut += ev.TokensOut
		report.Totals.TokensCached += cached
		totalEffectiveCache += effectiveCached
		if priced {
			totalCost += cost
			report.Totals.PricedCalls++
		} else {
			report.Totals.UnpricedCalls++
		}

		if ev.OutcomeStatus != nil {
			switch *ev.OutcomeStatus {
			case "error":
				report.Totals.Errors++
			case "timeout":
				report.Totals.Timeouts++
			case "cancelled":
				report.Totals.Cancelled++
			}
		}

		if isUnattr {
			unattrCalls++
			if priced {
				unattrCost += cost
				unattrPriced++
			} else {
				unattrUnpriced++
			}
		}
	}

	report.TimeStart = &minTS
	report.TimeEnd = &maxTS
	report.Totals.CachedPct = pct(totalEffectiveCache, report.Totals.TokensIn)
	if report.Totals.PricedCalls > 0 {
		tc := totalCost
		report.Totals.EstCostUSD = &tc
	}

	// Build unpriced model list in deterministic sorted order.
	for m := range unpricedSet {
		report.UnpricedModels = append(report.UnpricedModels, m)
	}
	sort.Strings(report.UnpricedModels)

	// Build unattributed summary.
	report.Unattributed.Calls = unattrCalls
	report.Unattributed.CallPct = pct(unattrCalls, report.Totals.Calls)
	report.Unattributed.Priced = unattrUnpriced == 0
	if unattrUnpriced == 0 && (unattrCalls == 0 || unattrPriced > 0) {
		uc := unattrCost
		report.Unattributed.EstCostUSD = &uc
		if report.Totals.UnpricedCalls == 0 && totalCost > 0 {
			cp := (unattrCost / totalCost) * 100
			report.Unattributed.CostPct = &cp
		}
	}

	// Materialize rows.
	rows := make([]Row, 0, len(buckets))
	for _, acc := range buckets {
		r := Row{
			Feature:       acc.key.feature,
			Model:         acc.key.model,
			Provider:      acc.key.provider,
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
			if totalCost > 0 && report.Totals.UnpricedCalls == 0 {
				sp := (acc.estCost / totalCost) * 100
				r.SharePct = &sp
			}
		}
		rows = append(rows, r)
	}

	// Deterministic sort:
	// 1. Fully priced rows before rows containing unpriced calls
	// 2. Estimated cost descending
	// 3. Calls descending
	// 4. Group key lexicographical ascending
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Priced != b.Priced {
			return a.Priced
		}
		if a.Priced && b.Priced && *a.EstCostUSD != *b.EstCostUSD {
			return *a.EstCostUSD > *b.EstCostUSD
		}
		if a.Calls != b.Calls {
			return a.Calls > b.Calls
		}
		if a.Feature != b.Feature {
			return a.Feature < b.Feature
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Provider < b.Provider
	})

	report.Rows = rows
	report.Recommendations = recommend.Generate(events, pack)
	return report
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
