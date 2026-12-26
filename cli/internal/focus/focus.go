// Package focus exports validated Ashline usage events as deterministic
// FinOps FOCUS 1.5 daily-rollup CSV records.
package focus

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/pricing"
)

const (
	// ServiceCategory is the FOCUS 1.5 ServiceCategory for LLM API usage.
	ServiceCategory = "AI and Machine Learning"
	// ServiceName is the FOCUS 1.5 ServiceName for LLM API usage.
	ServiceName = "LLM API"
	// ChargeCategory is the FOCUS 1.5 ChargeCategory for metered token usage.
	ChargeCategory = "Usage"
	// BillingCurrency is the Phase 1 billing currency.
	BillingCurrency = "USD"
	// ConsumedUnit is the FOCUS 1.5 unit for token consumption.
	ConsumedUnit = "Tokens"

	// CostBasisEstimated indicates all calls in the rollup were priced.
	CostBasisEstimated = "estimated"
	// CostBasisUnpriced indicates no calls in the rollup had model pricing.
	CostBasisUnpriced = "unpriced"
	// CostBasisPartial indicates a mix of priced and unpriced calls.
	CostBasisPartial = "partial"

	utcTimeLayout = "2006-01-02T15:04:05Z"
)

// Header defines the exact FOCUS 1.5 CSV columns emitted by Ashline.
// FOCUS 1.5 uses ServiceProviderName (ProviderName was removed in FOCUS 1.3+).
var Header = []string{
	"ChargePeriodStart",
	"ChargePeriodEnd",
	"ServiceProviderName",
	"ServiceCategory",
	"ServiceName",
	"ChargeCategory",
	"SkuId",
	"ResourceName",
	"BillingCurrency",
	"BilledCost",
	"EffectiveCost",
	"ConsumedQuantity",
	"ConsumedUnit",
	"Tags",
	"x_AshlineCostBasis",
	"x_AshlineCalls",
	"x_AshlineTokensIn",
	"x_AshlineTokensOut",
	"x_AshlineTokensCached",
}

// Row represents one deterministic UTC daily FOCUS 1.5 rollup row.
type Row struct {
	ChargePeriodStart    string
	ChargePeriodEnd      string
	ServiceProviderName  string
	SkuID                string
	ResourceName         string
	EffectiveCost        string
	ConsumedQuantity     int64
	Tags                 string
	xAshlineCostBasis    string
	xAshlineCalls        int64
	xAshlineTokensIn     int64
	xAshlineTokensOut    int64
	xAshlineTokensCached int64
}

type rollupKey struct {
	dayStart string
	dayEnd   string
	appID    string
	feature  string
	team     string
	env      string
	provider string
	model    string
}

type rollupAcc struct {
	key           rollupKey
	calls         int64
	tokensIn      int64
	tokensOut     int64
	tokensCached  int64
	estCost       float64
	pricedCalls   int64
	unpricedCalls int64
}

type tagsObject struct {
	AppID   string `json:"app_id,omitempty"`
	Feature string `json:"feature,omitempty"`
	Team    string `json:"team,omitempty"`
	Env     string `json:"env,omitempty"`
}

type priceFunc func(ev event.Event) (cost float64, priced bool)

// Accumulator incrementally aggregates events into UTC daily FOCUS 1.5 rollup
// buckets in O(groups) memory.
type Accumulator struct {
	pricer  priceFunc
	buckets map[rollupKey]*rollupAcc
}

// NewAccumulator creates a streaming FOCUS 1.5 CSV accumulator using pack.
func NewAccumulator(pack *intel.Pack) *Accumulator {
	if pack == nil {
		pack = intel.Embedded()
	}
	return newAccumulatorWithPricer(func(ev event.Event) (float64, bool) {
		var cached int64
		if ev.TokensCached != nil {
			cached = *ev.TokensCached
		}
		var cacheWrite int64
		if ev.TokensCacheWrite != nil {
			cacheWrite = *ev.TokensCacheWrite
		}
		return pricing.EstimateCostByProviderWithPackDetailed(pack, ev.Provider, ev.Model, ev.TokensIn, ev.TokensOut, cached, cacheWrite)
	})
}

func newAccumulatorWithPricer(pricer priceFunc) *Accumulator {
	return &Accumulator{
		pricer:  pricer,
		buckets: make(map[rollupKey]*rollupAcc),
	}
}

// Add folds a single event into its UTC daily rollup bucket.
func (a *Accumulator) Add(ev event.Event) {
	ts := ev.TS.UTC()
	dayStart := time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.AddDate(0, 0, 1)

	key := rollupKey{
		dayStart: dayStart.Format(utcTimeLayout),
		dayEnd:   dayEnd.Format(utcTimeLayout),
		appID:    ev.AppID,
		feature:  derefString(ev.Feature),
		team:     derefString(ev.Team),
		env:      derefString(ev.Env),
		provider: normalizeProvider(ev.Provider),
		model:    ev.Model,
	}

	acc, ok := a.buckets[key]
	if !ok {
		acc = &rollupAcc{key: key}
		a.buckets[key] = acc
	}

	var cached int64
	if ev.TokensCached != nil {
		cached = *ev.TokensCached
	}

	cost, priced := a.pricer(ev)
	acc.calls++
	acc.tokensIn += ev.TokensIn
	acc.tokensOut += ev.TokensOut
	acc.tokensCached += cached
	if priced {
		acc.estCost += cost
		acc.pricedCalls++
	} else {
		acc.unpricedCalls++
	}
}

// BuildRows materializes deterministically sorted FOCUS 1.5 rollup rows.
func (a *Accumulator) BuildRows() ([]Row, error) {
	if len(a.buckets) == 0 {
		return []Row{}, nil
	}

	rows := make([]Row, 0, len(a.buckets))
	for _, acc := range a.buckets {
		tags, err := marshalTags(acc.key.appID, acc.key.feature, acc.key.team, acc.key.env)
		if err != nil {
			return nil, err
		}

		basis := costBasis(acc.pricedCalls, acc.unpricedCalls)
		effectiveCost := ""
		if acc.pricedCalls > 0 {
			effectiveCost = formatCostUSD(acc.estCost)
		}

		rows = append(rows, Row{
			ChargePeriodStart:    acc.key.dayStart,
			ChargePeriodEnd:      acc.key.dayEnd,
			ServiceProviderName:  acc.key.provider,
			SkuID:                acc.key.provider + ":" + acc.key.model,
			ResourceName:         acc.key.appID,
			EffectiveCost:        effectiveCost,
			ConsumedQuantity:     acc.tokensIn + acc.tokensOut,
			Tags:                 tags,
			xAshlineCostBasis:    basis,
			xAshlineCalls:        acc.calls,
			xAshlineTokensIn:     acc.tokensIn,
			xAshlineTokensOut:    acc.tokensOut,
			xAshlineTokensCached: acc.tokensCached,
		})
	}

	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.ChargePeriodStart != b.ChargePeriodStart {
			return a.ChargePeriodStart < b.ChargePeriodStart
		}
		if a.ServiceProviderName != b.ServiceProviderName {
			return a.ServiceProviderName < b.ServiceProviderName
		}
		if a.SkuID != b.SkuID {
			return a.SkuID < b.SkuID
		}
		if a.ResourceName != b.ResourceName {
			return a.ResourceName < b.ResourceName
		}
		return a.Tags < b.Tags
	})

	return rows, nil
}

// WriteCSV writes FOCUS 1.5 daily-rollup CSV (including header row even for
// empty input) to w.
func (a *Accumulator) WriteCSV(w io.Writer) error {
	rows, err := a.BuildRows()
	if err != nil {
		return err
	}
	return writeRowsCSV(w, rows)
}

// BuildRows aggregates events by (UTC Day, app_id, feature, team, env, provider, model)
// using pack for cost estimation and returns deterministically sorted FOCUS 1.5 rows.
func BuildRows(events []event.Event, pack *intel.Pack) ([]Row, error) {
	acc := NewAccumulator(pack)
	for _, ev := range events {
		acc.Add(ev)
	}
	return acc.BuildRows()
}

func buildRowsWithPricer(events []event.Event, pricer priceFunc) ([]Row, error) {
	acc := newAccumulatorWithPricer(pricer)
	for _, ev := range events {
		acc.Add(ev)
	}
	return acc.BuildRows()
}

// WriteCSV writes FOCUS 1.5 daily-rollup CSV (including header row even for
// empty input) to w.
func WriteCSV(w io.Writer, events []event.Event, pack *intel.Pack) error {
	acc := NewAccumulator(pack)
	for _, ev := range events {
		acc.Add(ev)
	}
	return acc.WriteCSV(w)
}

func writeRowsCSV(w io.Writer, rows []Row) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(Header); err != nil {
		return err
	}
	for _, r := range rows {
		record := []string{
			r.ChargePeriodStart,
			r.ChargePeriodEnd,
			r.ServiceProviderName,
			ServiceCategory,
			ServiceName,
			ChargeCategory,
			r.SkuID,
			r.ResourceName,
			BillingCurrency,
			"", // BilledCost is intentionally empty in Phase 1 local probe mode.
			r.EffectiveCost,
			strconv.FormatInt(r.ConsumedQuantity, 10),
			ConsumedUnit,
			r.Tags,
			r.xAshlineCostBasis,
			strconv.FormatInt(r.xAshlineCalls, 10),
			strconv.FormatInt(r.xAshlineTokensIn, 10),
			strconv.FormatInt(r.xAshlineTokensOut, 10),
			strconv.FormatInt(r.xAshlineTokensCached, 10),
		}
		if err := cw.Write(record); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func normalizeProvider(p string) string {
	return strings.ToLower(strings.TrimSpace(p))
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func costBasis(pricedCalls, unpricedCalls int64) string {
	switch {
	case unpricedCalls == 0:
		return CostBasisEstimated
	case pricedCalls == 0:
		return CostBasisUnpriced
	default:
		return CostBasisPartial
	}
}

func formatCostUSD(v float64) string {
	if v == 0 {
		return "0.000000"
	}
	s := strconv.FormatFloat(v, 'f', 6, 64)
	if s == "-0.000000" {
		return "0.000000"
	}
	return s
}

func marshalTags(appID, feature, team, env string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(tagsObject{
		AppID:   appID,
		Feature: feature,
		Team:    team,
		Env:     env,
	}); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}
