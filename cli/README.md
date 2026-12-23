# Ashline CLI (Go)

Zero-daemon local CLI for deterministic LLM cost attribution. Built with the Go standard library (zero external dependencies) and consumes local JSONL usage events conforming to [`schema/event.v1.json`](../schema/event.v1.json).

## Build

Requires Go 1.26+.

```bash
cd cli
go build -o ashline ./cmd/ashline
```

## Usage

```bash
ashline analyze [path] [--by feature|model|feature,model] [--format table|json]
ashline version
ashline help
```

### Flags & Arguments

| Option | Default | Description |
| --- | --- | --- |
| `[path]` | `.ashline/events.jsonl` | Path to JSONL event log. Pass `-` to read from `stdin`. |
| `--by` | `feature` | Grouping dimension(s): `feature`, `model`, or `feature,model`. |
| `--format` | `table` | Output format: `table` (ASCII summary) or `json` (structured report). |

### Exit Codes

- `0` — Success (including empty input or files where all lines were skipped)
- `1` — I/O or runtime error (for example, missing input file)
- `2` — Invalid command, argument, or flag

### Examples

```bash
# Default: read .ashline/events.jsonl grouped by feature
./ashline analyze

# Analyze a specific file grouped by model
./ashline analyze ../schema/examples/valid.jsonl --by model

# Pipe JSONL from stdin as structured JSON
cat events.jsonl | ./ashline analyze - --by feature,model --format json
```

## Pricing Note

Phase 1 ships a small **static fallback USD price table** (`internal/pricing`) covering common models (`gpt-4.1`, `gpt-4.1-mini`, `gpt-4.1-nano`, `gpt-4o`, `gpt-4o-mini`, `o3-mini`, `claude-sonnet-4-5`) per 1M input / cached-input / output tokens.

This table is a temporary fallback until the pull-only model intelligence pack lands in a subsequent iteration. Models absent from the table display `n/a` and are listed under `Unpriced models`.

## Tests & Checks

```bash
cd cli
test -z "$(gofmt -l .)"
go vet ./...
go test -race -v ./...
```
