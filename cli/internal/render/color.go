package render

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// ColorMode controls whether ANSI color escape sequences are emitted in table output.
type ColorMode string

const (
	ColorAuto   ColorMode = "auto"
	ColorAlways ColorMode = "always"
	ColorNever  ColorMode = "never"
)

// Options configures optional rendering behavior for WriteWithOptions.
type Options struct {
	Color ColorMode
}

// ParseColorMode validates and parses the --color flag value.
func ParseColorMode(s string) (ColorMode, error) {
	switch ColorMode(s) {
	case ColorAuto, ColorAlways, ColorNever:
		return ColorMode(s), nil
	default:
		return "", fmt.Errorf("invalid --color value %q (must be auto, always, or never)", s)
	}
}

func resolveColor(w io.Writer, mode ColorMode, getenv func(string) string) bool {
	switch mode {
	case ColorAlways:
		return true
	case ColorNever:
		return false
	case ColorAuto, "":
		if getenv("NO_COLOR") != "" {
			return false
		}
		if force := getenv("CLICOLOR_FORCE"); force != "" && force != "0" {
			return true
		}
		if strings.EqualFold(getenv("TERM"), "dumb") {
			return false
		}
		f, ok := w.(*os.File)
		if !ok {
			return false
		}
		fi, err := f.Stat()
		if err != nil {
			return false
		}
		return (fi.Mode() & os.ModeCharDevice) != 0
	default:
		return false
	}
}

const (
	ansiReset = "\x1b[0m"
	ansiDim   = "\x1b[2m"
	ansiBold  = "\x1b[1m"
	ansiCyan  = "\x1b[1;36m"
	ansiGreen = "\x1b[32m"
	ansiAmber = "\x1b[33m"
	ansiRed   = "\x1b[31m"
)

type palette struct {
	enabled bool
}

func newPalette(enabled bool) palette {
	return palette{enabled: enabled}
}

func (p palette) wrap(code, s string) string {
	if !p.enabled || s == "" {
		return s
	}
	return code + s + ansiReset
}

func (p palette) dim(s string) string   { return p.wrap(ansiDim, s) }
func (p palette) bold(s string) string  { return p.wrap(ansiBold, s) }
func (p palette) cyan(s string) string  { return p.wrap(ansiCyan, s) }
func (p palette) green(s string) string { return p.wrap(ansiGreen, s) }
func (p palette) amber(s string) string { return p.wrap(ansiAmber, s) }
func (p palette) red(s string) string   { return p.wrap(ansiRed, s) }
