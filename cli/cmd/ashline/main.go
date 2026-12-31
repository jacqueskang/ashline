// Command ashline is the zero-daemon local CLI for Ashline LLM cost attribution.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/focus"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/recommend"
	"github.com/jacqueskang/ashline/cli/internal/render"
)

var version = "0.6.3"

const usageText = `Ashline CLI — local LLM cost attribution

Usage:
  ashline analyze <path...|-> [--config <file>] [--by <dims>] [--format table|json|focus] [--since <range>] [--until <range>] [--exclude-providers <list>] [--ignore <rules>] [--provider-fallback <provider>] [intel flags]
  ashline version
  ashline help

Defaults:
  path     OTLP JSON trace export file or directory (recursive, supports gzip; use "-" for stdin)
  --config ./ashline.toml if present (CLI flags override config values)
  --by     app_id,model (comma-separated: agent, model, app_id, env)
  --format table
  --color  auto (auto-detects TTY; respects NO_COLOR, CLICOLOR_FORCE, TERM=dumb)

Filtering & options:
  --since <range>    Include only events on/after range (e.g. 7d, 24h, 2026-12-20, RFC3339)
  --until <range>    Exclude events on/after range (half-open [since, until))
  --exclude-providers <list>  Comma-separated providers excluded from switch suggestions
  --ignore <rules>  Comma-separated rule codes or IDs to suppress (e.g. ASH105,batch_api)
  --provider-fallback <provider>  Provider for GenAI usage missing one

Intel flags:
  --intel <file>     Load model intelligence pack strictly from a local JSON file (zero network)
  --offline          Disable network requests; prefer local cache over embedded snapshot
  --refresh-intel    Bypass 24h cache TTL and check upstream (env: ASHLINE_INTEL_URL)

Exit codes:
  0  success (including empty input)
  1  I/O or runtime error
  2  invalid arguments or flags
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usageText)
		return 0
	case "version", "--version":
		fmt.Fprintf(stdout, "ashline %s\n", version)
		return 0
	case "analyze":
		return runAnalyze(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ashline: unknown command %q\n\n%s", args[0], usageText)
		return 2
	}
}

func runAnalyze(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	fs.SetOutput(stderr)

	configPath := fs.String("config", "", "path to ashline.toml config file (auto-loads ./ashline.toml if present)")
	byStr := fs.String("by", string(analyze.GroupByAppModel), "grouping dimension(s): comma-separated agent, model, app_id, env")
	formatStr := fs.String("format", string(render.FormatTable), "output format: table, json, or focus")
	colorStr := fs.String("color", string(render.ColorAuto), "color mode for table output: auto, always, or never")
	sinceStr := fs.String("since", "", "include only events on or after range (e.g. 7d, 24h, YYYY-MM-DD, RFC3339)")
	untilStr := fs.String("until", "", "exclude events on or after range (half-open [since, until))")
	excludeProviders := fs.String("exclude-providers", "", "comma-separated providers excluded from cross-provider switch suggestions")
	ignoreRules := fs.String("ignore", "", "comma-separated rule codes or IDs to suppress")
	providerFallback := fs.String("provider-fallback", "", "provider for GenAI usage missing one")
	intelFile := fs.String("intel", "", "path to a local model intelligence pack JSON file")
	offline := fs.Bool("offline", false, "disable network requests; use local cache or embedded snapshot")
	refreshIntel := fs.Bool("refresh-intel", false, "bypass cache TTL and refresh model intelligence pack")

	flagArgs, posArgs, err := splitFlagsAndPositionals(args)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 2
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	// Any remaining args after flag parsing (e.g. after `--`) are positional.
	posArgs = append(posArgs, fs.Args()...)
	if len(posArgs) == 0 {
		fmt.Fprintln(stderr, "ashline analyze: specify an OTLP JSON trace file, a directory, or '-' for stdin")
		return 2
	}

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	cfg, _, err := loadConfig(strings.TrimSpace(*configPath))
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 2
	}

	if !setFlags["offline"] && cfg.Offline != nil {
		*offline = *cfg.Offline
	}
	if !setFlags["intel"] && cfg.Intel != nil {
		*intelFile = *cfg.Intel
	}

	excludeRaw := *excludeProviders
	if !setFlags["exclude-providers"] && len(cfg.ExcludeProviders) > 0 {
		excludeRaw = strings.Join(cfg.ExcludeProviders, ",")
	}
	ignoreRaw := *ignoreRules
	if !setFlags["ignore"] && len(cfg.Ignore) > 0 {
		ignoreRaw = strings.Join(cfg.Ignore, ",")
	}

	groupBy, err := analyze.ParseGroupBy(*byStr)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 2
	}
	format, err := render.ParseFormat(*formatStr)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 2
	}
	colorMode, err := render.ParseColorMode(*colorStr)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 2
	}
	excludedProviders, err := parseProviderList(excludeRaw)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 2
	}
	ignoredRules, err := parseIgnoreRules(ignoreRaw)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 2
	}

	providerFallbackSource := "--provider-fallback"
	providerFallbackRaw := *providerFallback
	if !setFlags["provider-fallback"] {
		providerFallbackSource = "provider_fallback in ashline.toml"
		providerFallbackRaw = cfg.ProviderFallback
	}
	providerFallbackID := strings.ToLower(strings.TrimSpace(providerFallbackRaw))
	if providerFallbackID != "" && !event.ValidProviderID(providerFallbackID) {
		fmt.Fprintf(stderr, "ashline analyze: %s requires one provider ID\n", providerFallbackSource)
		return 2
	}

	now := time.Now()
	var since *time.Time
	if *sinceStr != "" {
		t, err := parseSince(*sinceStr, now)
		if err != nil {
			fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
			return 2
		}
		since = &t
	}
	var until *time.Time
	if *untilStr != "" {
		t, err := parseUntil(*untilStr, now)
		if err != nil {
			fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
			return 2
		}
		until = &t
	}
	if since != nil && until != nil && !until.After(*since) {
		fmt.Fprintf(stderr, "ashline analyze: --until (%s) must be after --since (%s)\n",
			until.UTC().Format(time.RFC3339), since.UTC().Format(time.RFC3339))
		return 2
	}

	targets, source, err := resolveTargets(posArgs)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: failed to read %q: %v\n", source, err)
		return 1
	}

	intelRes, err := intel.Load(intel.Options{
		FilePath: *intelFile,
		Offline:  *offline,
		Refresh:  *refreshIntel,
		Stderr:   stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 1
	}

	opts := streamOptions{
		since:            since,
		until:            until,
		providerFallback: providerFallbackID,
	}

	if format == render.FormatFocus {
		focusAcc := focus.NewAccumulator(intelRes.Pack)
		summary, err := streamEvents(targets, source, stdin, opts, focusAcc.Add)
		if err != nil {
			fmt.Fprintf(stderr, "ashline analyze: failed to read %q: %v\n", summary.Source, err)
			return 1
		}
		reportInputDiagnostics(stderr, summary)
		if err := focusAcc.WriteCSV(stdout); err != nil {
			fmt.Fprintf(stderr, "ashline analyze: failed to render focus CSV: %v\n", err)
			return 1
		}
		return 0
	}

	acc := analyze.NewAccumulatorWithOptions(source, groupBy, intelRes.Pack, intelRes.Source, recommend.Options{
		ExcludeProviders: excludedProviders,
		IgnoreRules:      ignoredRules,
	})
	summary, err := streamEvents(targets, source, stdin, opts, acc.Add)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: failed to read %q: %v\n", summary.Source, err)
		return 1
	}
	reportInputDiagnostics(stderr, summary)
	acc.SetScanStats(summary.SkippedLines, summary.IgnoredLines, summary.DuplicatesSkipped)
	report := acc.Build()
	if err := render.WriteWithOptions(stdout, report, format, render.Options{Color: colorMode}); err != nil {
		fmt.Fprintf(stderr, "ashline analyze: failed to render output: %v\n", err)
		return 1
	}
	return 0
}

func reportInputDiagnostics(stderr io.Writer, summary streamSummary) {
	if summary.MissingUsageSpans > 0 {
		fmt.Fprintf(stderr, "ashline analyze: skipped %d GenAI inference spans missing input or output token counts\n", summary.MissingUsageSpans)
	}
	if summary.MissingModelSpans > 0 {
		fmt.Fprintf(stderr, "ashline analyze: %d GenAI usage spans are missing a model; include the related parent spans and any rotated trace files\n", summary.MissingModelSpans)
	}
	if summary.MissingProviderSpans > 0 {
		fmt.Fprintf(stderr, "ashline analyze: %d GenAI usage spans are missing a provider; set provider_fallback in ashline.toml or pass --provider-fallback\n", summary.MissingProviderSpans)
	}
	if summary.MatchedSpans == 0 && summary.MissingModelSpans == 0 && summary.MissingProviderSpans == 0 {
		fmt.Fprintln(stderr, "ashline analyze: no matching GenAI inference spans; provide an OTLP JSON trace export with resourceSpans and token usage")
	}
}

// splitFlagsAndPositionals accepts paths before or after options and reserves
// "-" as a positional stdin marker.
func splitFlagsAndPositionals(args []string) (flagArgs, posArgs []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			posArgs = append(posArgs, a)
			continue
		}
		// Flag token.
		flagArgs = append(flagArgs, a)
		if !strings.Contains(a, "=") && flagTakesValue(a) {
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("flag %s requires a value", a)
			}
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return flagArgs, posArgs, nil
}

func parseProviderList(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	providers := strings.Split(value, ",")
	seen := make(map[string]struct{}, len(providers))
	for i, provider := range providers {
		provider = strings.ToLower(strings.TrimSpace(provider))
		if provider == "" {
			return nil, fmt.Errorf("--exclude-providers contains an empty provider")
		}
		if _, ok := seen[provider]; ok {
			return nil, fmt.Errorf("--exclude-providers contains duplicate provider %q", provider)
		}
		seen[provider] = struct{}{}
		providers[i] = provider
	}
	return providers, nil
}

func parseIgnoreRules(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	rules := strings.Split(value, ",")
	seen := make(map[string]struct{}, len(rules))
	for i, raw := range rules {
		value := strings.TrimSpace(raw)
		if value == "" {
			return nil, fmt.Errorf("--ignore contains an empty rule")
		}
		spec, ok := recommend.LookupRule(value)
		if !ok {
			return nil, fmt.Errorf("--ignore contains unknown rule %q", value)
		}
		if _, duplicate := seen[spec.ID]; duplicate {
			return nil, fmt.Errorf("--ignore contains duplicate rule %q", value)
		}
		seen[spec.ID] = struct{}{}
		rules[i] = spec.ID
	}
	return rules, nil
}

func flagTakesValue(f string) bool {
	trimmed := strings.TrimLeft(f, "-")
	switch trimmed {
	case "config", "by", "format", "color", "since", "until", "intel", "exclude-providers", "ignore", "provider-fallback":
		return true
	default:
		return false
	}
}
