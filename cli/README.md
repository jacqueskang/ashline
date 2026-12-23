# Ashline CLI (Go)

Zero-daemon local CLI for deterministic LLM cost attribution and optimization recommendations. Built with the Go standard library (zero external dependencies) and consumes local JSONL usage events conforming to [`schema/event.v1.json`](../schema/event.v1.json).

## Build

Requires Go 1.26+.

```bash
cd cli
go build -o ashline ./cmd/ashline
```

## Usage

```bash
ashline analyze [path] [--by feature|model|feature,model] [--format table|json] [intel flags]
ashline version
ashline help
```

### Flags & Arguments

| Option | Default | Description |
| --- | --- | --- |
| `[path]` | `.ashline/events.jsonl` | Path to JSONL event log. Pass `-` to read from `stdin`. |
| `--by` | `feature` | Grouping dimension(s): `feature`, `model`, or `feature,model`. |
| `--format` | `table` | Output format: `table` (ASCII summary) or `json` (structured report). |
| `--intel <file>` | *(unset)* | Load model intelligence pack strictly from a local JSON file (zero network). |
| `--intel-url <url>` | repo `main` raw URL | Override pull-only intelligence pack URL (also via `ASHLINE_INTEL_URL`). |
| `--offline` | `false` | Disable network requests; prefer local cache over embedded snapshot. |
| `--refresh-intel` | `false` | Bypass the 24-hour cache TTL and check upstream for an updated pack. |

### Exit Codes

- `0` — Success (including empty input or files where all lines were skipped)
- `1` — I/O or runtime error (for example, missing input file or invalid `--intel` file)
- `2` — Invalid command, argument, or flag

### Examples

```bash
# Default: read .ashline/events.jsonl grouped by feature
./ashline analyze

# Analyze offline using cached or embedded intelligence pack
./ashline analyze ../schema/examples/valid.jsonl --by model --offline

# Load an explicit local intel pack and output structured JSON
./ashline analyze ../schema/examples/valid.jsonl --intel ../intel/models.v1.json --format json

# Pipe JSONL from stdin
cat events.jsonl | ./ashline analyze - --by feature,model --offline
```

## Pull-Only Model Intelligence Pack

The CLI loads pricing, caching, batching, and model replacement metadata from a versioned JSON pack conforming to [`schema/intel.v1.json`](../schema/intel.v1.json) (default snapshot: [`intel/models.v1.json`](../intel/models.v1.json), also embedded in the binary as `cli/internal/intel/snapshot.v1.json`).

Load priority and fail-open behavior:

1. `--intel <file>`: strict local load, zero network access.
2. Fresh local cache (`$ASHLINE_CACHE_DIR/intel.v1.json` or `os.UserCacheDir()/ashline/intel.v1.json`, TTL 24h) when `--refresh-intel` is not set.
3. `--offline`: stale valid cache if present, otherwise the embedded snapshot (zero network).
4. Single pull-only HTTP `GET` (3s timeout, 2 MiB max, `If-None-Match` ETag support, zero user/event data). On any network or validation failure, the CLI prints one concise warning to `stderr` and falls back to stale cache or the embedded snapshot.

Models absent from the pack display `n/a` and are listed under `Unpriced models`.

## Deterministic Optimization Rules

All recommendations are computed locally with zero token usage:

- **Tier 1 (zero quality risk):**
  - `lossless_upgrade` — same-provider drop-in replacement that is strictly cheaper on observed tokens.
  - `prompt_caching` — groups with `>= 10` calls, avg `tokens_in >= 1000`, and `< 20%` cache hit rate (estimates savings using a conservative 50% cacheable-prefix assumption).
  - `retry_error_waste` — groups with `>= 3` errors/timeouts and `>= 5%` failure rate, or `>= 5` total retries.
  - `batch_api` — groups with `>= 50` calls, `>= 90%` non-streaming, `>= $0.10` estimated spend, and Batch API support.
- **Tier 2 (verify quality first):**
  - `downgrade_candidate` — `flagship` / `mid` groups with `>= 10` calls, avg `tokens_out <= 300`, and a lower-tier candidate saving `>= 30%`.

## Tests & Checks

```bash
cd cli
test -z "$(gofmt -l .)"
go vet ./...
go test -race -v ./...
```
