package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/focus"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
	"github.com/jacqueskang/ashline/cli/internal/render"
)

type reportFlags struct {
	configPath       string
	byStr            string
	formatStr        string
	colorStr         string
	excludeProviders string
	ignoreRules      string
	providerFallback string
	intelFile        string
	offline          bool
	refreshIntel     bool
}

func (flags *reportFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&flags.configPath, "config", "", "path to ashline.toml config file (auto-loads ./ashline.toml if present)")
	fs.StringVar(&flags.byStr, "by", string(analyze.GroupByAppModel), "grouping dimension(s): comma-separated agent, model, app_id, env")
	fs.StringVar(&flags.formatStr, "format", string(render.FormatTable), "output format: table, json, or focus")
	fs.StringVar(&flags.colorStr, "color", string(render.ColorAuto), "color mode for table output: auto, always, or never")
	fs.StringVar(&flags.excludeProviders, "exclude-providers", "", "comma-separated providers excluded from cross-provider switch suggestions")
	fs.StringVar(&flags.ignoreRules, "ignore", "", "comma-separated rule codes or IDs to suppress")
	fs.StringVar(&flags.providerFallback, "provider-fallback", "", "provider for GenAI usage missing one")
	fs.StringVar(&flags.intelFile, "intel", "", "path to a local model intelligence pack JSON file")
	fs.BoolVar(&flags.offline, "offline", false, "disable network requests; use local cache or embedded snapshot")
	fs.BoolVar(&flags.refreshIntel, "refresh-intel", false, "bypass cache TTL and refresh model intelligence pack")
}

type reportSettings struct {
	groupBy          analyze.GroupBy
	format           render.Format
	color            render.ColorMode
	providerFallback string
	recommendations  recommend.Options
	intelOptions     intel.Options
}

func (f reportFlags) resolve(fs *flag.FlagSet) (reportSettings, error) {
	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	cfg, _, err := loadConfig(strings.TrimSpace(f.configPath))
	if err != nil {
		return reportSettings{}, err
	}

	if !setFlags["offline"] && cfg.Offline != nil {
		f.offline = *cfg.Offline
	}
	if !setFlags["intel"] && cfg.Intel != nil {
		f.intelFile = *cfg.Intel
	}

	excludeRaw := f.excludeProviders
	if !setFlags["exclude-providers"] && len(cfg.ExcludeProviders) > 0 {
		excludeRaw = strings.Join(cfg.ExcludeProviders, ",")
	}
	ignoreRaw := f.ignoreRules
	if !setFlags["ignore"] && len(cfg.Ignore) > 0 {
		ignoreRaw = strings.Join(cfg.Ignore, ",")
	}

	groupBy, err := analyze.ParseGroupBy(f.byStr)
	if err != nil {
		return reportSettings{}, err
	}
	format, err := render.ParseFormat(f.formatStr)
	if err != nil {
		return reportSettings{}, err
	}
	colorMode, err := render.ParseColorMode(f.colorStr)
	if err != nil {
		return reportSettings{}, err
	}
	excludedProviders, err := parseProviderList(excludeRaw)
	if err != nil {
		return reportSettings{}, err
	}
	ignoredRules, err := parseIgnoreRules(ignoreRaw)
	if err != nil {
		return reportSettings{}, err
	}

	providerFallbackSource := "--provider-fallback"
	providerFallbackRaw := f.providerFallback
	if !setFlags["provider-fallback"] {
		providerFallbackSource = "provider_fallback in ashline.toml"
		providerFallbackRaw = cfg.ProviderFallback
	}
	providerFallbackID := strings.ToLower(strings.TrimSpace(providerFallbackRaw))
	if providerFallbackID != "" && !event.ValidProviderID(providerFallbackID) {
		return reportSettings{}, fmt.Errorf("%s requires one provider ID", providerFallbackSource)
	}

	return reportSettings{
		groupBy:          groupBy,
		format:           format,
		color:            colorMode,
		providerFallback: providerFallbackID,
		recommendations:  recommend.Options{ExcludeProviders: excludedProviders, IgnoreRules: ignoredRules},
		intelOptions:     intel.Options{FilePath: f.intelFile, Offline: f.offline, Refresh: f.refreshIntel},
	}, nil
}

func (s reportSettings) loadIntel(stderr io.Writer) (*intel.Result, error) {
	s.intelOptions.Stderr = stderr
	return intel.Load(s.intelOptions)
}

type usageReport struct {
	add   func(event.Event)
	write func(io.Writer, streamSummary) error
}

func (s reportSettings) newReport(source string, intelRes *intel.Result) usageReport {
	if s.format == render.FormatFocus {
		acc := focus.NewAccumulator(intelRes.Pack)
		return usageReport{add: acc.Add, write: func(w io.Writer, _ streamSummary) error {
			if err := acc.WriteCSV(w); err != nil {
				return fmt.Errorf("failed to render focus CSV: %w", err)
			}
			return nil
		}}
	}

	acc := analyze.NewAccumulatorWithOptions(source, s.groupBy, intelRes.Pack, intelRes.Source, s.recommendations)
	return usageReport{add: acc.Add, write: func(w io.Writer, summary streamSummary) error {
		acc.SetScanStats(summary.SkippedLines, summary.IgnoredLines, summary.DuplicatesSkipped)
		if err := render.WriteWithOptions(w, acc.Build(), s.format, render.Options{Color: s.color}); err != nil {
			return fmt.Errorf("failed to render output: %w", err)
		}
		return nil
	}}
}
