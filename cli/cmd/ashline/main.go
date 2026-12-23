// Command ashline is the zero-daemon local CLI for Ashline LLM cost attribution.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/analyze"
	"github.com/jacqueskang/ashline/cli/internal/event"
	"github.com/jacqueskang/ashline/cli/internal/focus"
	"github.com/jacqueskang/ashline/cli/internal/intel"
	"github.com/jacqueskang/ashline/cli/internal/render"
)

var version = "0.1.3"

const defaultPath = ".ashline/events.jsonl"

const usageText = `Ashline CLI — local LLM cost attribution

Usage:
  ashline analyze [path] [--by feature|model|feature,model] [--format table|json|focus] [intel flags]
  ashline version
  ashline help

Defaults:
  path     .ashline/events.jsonl (use "-" to read from stdin)
  --by     feature
  --format table

Intel flags:
  --intel <file>     Load model intelligence pack strictly from a local JSON file (zero network)
  --intel-url <url>  Override pull-only intel pack URL (env: ASHLINE_INTEL_URL)
  --offline          Disable network requests; prefer local cache over embedded snapshot
  --refresh-intel    Bypass 24h cache TTL and check upstream for an updated pack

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

	byStr := fs.String("by", string(analyze.GroupByFeature), "grouping dimension: feature, model, or feature,model")
	formatStr := fs.String("format", string(render.FormatTable), "output format: table, json, or focus")
	intelFile := fs.String("intel", "", "path to a local model intelligence pack JSON file")
	intelURL := fs.String("intel-url", "", "override pull-only model intelligence pack URL")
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
	if len(posArgs) > 1 {
		fmt.Fprintf(stderr, "ashline analyze: expected at most 1 path argument, got %d\n", len(posArgs))
		return 2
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

	path := defaultPath
	if len(posArgs) == 1 {
		path = posArgs[0]
	}

	var (
		reader io.Reader
		source string
	)
	if path == "-" {
		reader = stdin
		source = "stdin"
	} else {
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintf(stderr, "ashline analyze: failed to open %q: %v\n", path, err)
			return 1
		}
		defer f.Close()
		reader = f
		source = path
	}

	parsed, err := event.ParseJSONL(reader)
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: failed to read %q: %v\n", source, err)
		return 1
	}

	intelRes, err := intel.Load(intel.Options{
		FilePath: *intelFile,
		URL:      *intelURL,
		Offline:  *offline,
		Refresh:  *refreshIntel,
		Stderr:   stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ashline analyze: %v\n", err)
		return 1
	}

	if format == render.FormatFocus {
		if err := focus.WriteCSV(stdout, parsed.Events, intelRes.Pack); err != nil {
			fmt.Fprintf(stderr, "ashline analyze: failed to render focus CSV: %v\n", err)
			return 1
		}
		return 0
	}

	report := analyze.RunWithIntel(source, parsed.Events, parsed.SkippedLines, groupBy, intelRes.Pack, intelRes.Source)
	if err := render.Write(stdout, report, format); err != nil {
		fmt.Fprintf(stderr, "ashline analyze: failed to render output: %v\n", err)
		return 1
	}
	return 0
}

// splitFlagsAndPositionals allows `[path]` to appear either before or after
// `--by` / `--format` flags while preserving standard Go flag handling and `-`
// as a positional stdin marker.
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

func flagTakesValue(f string) bool {
	trimmed := strings.TrimLeft(f, "-")
	return trimmed == "by" || trimmed == "format" || trimmed == "intel" || trimmed == "intel-url"
}
