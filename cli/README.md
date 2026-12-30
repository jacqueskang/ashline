# Ashline CLI (Go)

Zero-daemon local CLI for deterministic LLM cost attribution and optimization recommendations. Distributed as a single static binary and consumes local JSONL usage events conforming to [`schema/event.v1.json`](../schema/event.v1.json).

## Install

Install the pre-built static binary (Linux / macOS, SHA-256 verified):

```bash
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/scripts/install.sh | sh
```

Or build from source (requires Go 1.26+):

```bash
cd cli
go build -o ashline ./cmd/ashline
```

> Note: `ashline` (this CLI binary) and `pip install ashline` (the Python SDK) are installed separately.

## Usage

```bash
ashline analyze [path...] [--by <dims>] [--format table|json|focus] [--since <range>] [--until <range>] [--otel-genai] [--otel-feature-attr <key>] [intel flags]
ashline version
ashline help
```

### Flags & Arguments

| Option | Default | Description |
| --- | --- | --- |
| `[path...]` | `.ashline` | One or more files, directories (scanned recursively; transparent gzip by magic bytes, cloud log envelopes & OTLP JSON), or `-` for `stdin`. |
| `--config <file>` | `./ashline.toml` *(if present)* | Path to a TOML project config file. CLI flags always override config values. |
| `--by` | `feature` | Comma-separated grouping dimension(s): `feature`, `model`, `app_id`, `team`, `env` (ignored for `--format focus`). |
| `--format` | `table` | Output format: `table` (ASCII summary), `json` (structured report), or `focus` (FinOps FOCUS 1.5 daily-rollup CSV). |
| `--since <range>` | *(unset)* | Include only events on/after relative window (`7d`, `24h`) or UTC date/timestamp (`YYYY-MM-DD`, RFC 3339). |
| `--until <range>` | *(unset)* | Exclude events on/after range (half-open `[since, until)` window with +1 day conservative date-path pruning buffer). |
| `--otel-genai` | `false` | Also scan third-party standard `gen_ai.*` OTLP spans/logs without an Ashline SDK (ignores prompt/completion payloads in memory). |
| `--otel-feature-attr <key>` | *(unset)* | OTel attribute key mapped to `feature` in `--otel-genai` mode (e.g. `app.feature`). |
| `--intel <file>` | *(unset)* | Load model intelligence pack strictly from a local JSON file (zero network). |
| `--offline` | `false` | Disable network requests; prefer local cache over embedded snapshot. |
| `--refresh-intel` | `false` | Bypass the 24-hour cache TTL and check upstream for an updated pack (override URL via `ASHLINE_INTEL_URL`). |

### Configuration (`ashline.toml`)

Keep team-wide defaults in a git-tracked `ashline.toml` (auto-loaded from the current directory, or passed via `--config <file>`). Unknown keys are rejected to catch typos early, and CLI flags always win over config values:

```toml
# Persistent rule suppressions and provider policies
ignore = ["ASH105"]
exclude_providers = ["deepseek", "xai"]

# Zero-SDK OpenTelemetry scanning defaults
otel_genai = true
otel_feature_attr = "app.feature"

# Optional air-gapped intel settings
offline = false
# intel = "./models.json"
```

### Exit Codes

- `0` — Success (including empty input or files where all lines were skipped)
- `1` — I/O or runtime error (for example, missing input file or invalid `--intel` file)
- `2` — Invalid command, argument, or flag

### Examples

```bash
# Default: scan .ashline/ (daily rotated events-YYYY-MM-DD.jsonl & events.jsonl)
./ashline analyze

# Filter to the last 7 days (skips older daily files)
./ashline analyze --since 7d --by feature,model

# Analyze offline using cached or embedded intelligence pack
./ashline analyze ../schema/examples/valid.jsonl --by model --offline

# Load an explicit local intel pack and output structured JSON
./ashline analyze ../schema/examples/valid.jsonl --intel internal/intel/snapshot.v1.json --format json

# Export deterministic FOCUS 1.5 daily-rollup CSV
./ashline analyze ../schema/examples/valid.jsonl --format focus --offline > focus.csv

# Pipe JSONL from stdin
cat events.jsonl | ./ashline analyze - --by feature,model --offline

# Production Containers / Kubernetes (with ASHLINE_EXPORTER=stdout in your app)
kubectl logs -l app=support-bot --since=24h | ashline analyze - --by app_id,feature,model

# Multi-replica archive directory (recursive .gz, cloud envelopes, Ashline OTLP JSON, deduped)
ashline analyze ./prod-logs/ --since 2026-12-01 --until 2027-01-01 --by app_id,feature
```

See [`docs/production-recipes.md`](../docs/production-recipes.md) for K8s Fluent Bit, AWS Lambda Firehose, GCP Cloud Run, and OTel Collector configs.

## FOCUS 1.5 CSV Export (`--format focus`)

Aggregates valid events by `(UTC Day, app_id, feature, team, env, provider, model)` and writes RFC 4180 CSV sorted ascending by `(ChargePeriodStart, ServiceProviderName, SkuId, ResourceName, Tags)`. Empty input still emits the header row and exits `0`. `stderr` only prints when intel fallback warnings occur.

| Column | Semantics |
| --- | --- |
| `ChargePeriodStart` | UTC day start (`YYYY-MM-DDT00:00:00Z`). |
| `ChargePeriodEnd` | Next UTC day start (`YYYY-MM-DDT00:00:00Z`, half-open `[start, end)`). |
| `ServiceProviderName` | Normalized `provider` (FOCUS 1.5; `ProviderName` was removed in 1.3+). |
| `ServiceCategory` | `"AI and Machine Learning"`. |
| `ServiceName` | `"LLM API"`. |
| `ChargeCategory` | `"Usage"`. |
| `SkuId` | `<provider>:<model>`. |
| `ResourceName` | `app_id`. |
| `BillingCurrency` | `"USD"`. |
| `BilledCost` | Always empty (`""`) in Phase 1 local probe mode (estimates are never reported as billed costs). |
| `EffectiveCost` | Estimated USD formatted to 6 decimal places when priced (`""` when fully unpriced; priced subtotal when `partial`). |
| `ConsumedQuantity` | `tokens_in + tokens_out`. |
| `ConsumedUnit` | `"Tokens"`. |
| `Tags` | Deterministic JSON object with non-empty tags in fixed key order: `app_id`, `feature`, `team`, `env`. |
| `x_AshlineCostBasis` | `estimated`, `unpriced`, or `partial`. |
| `x_AshlineCalls` | Total call count in the rollup. |
| `x_AshlineTokensIn` | Sum of `tokens_in`. |
| `x_AshlineTokensOut` | Sum of `tokens_out`. |
| `x_AshlineTokensCached` | Sum of `tokens_cached`. |

## Pull-Only Model Intelligence Pack

The CLI loads pricing, caching, batching, and model replacement metadata from a versioned JSON pack conforming to [`schema/intel.v1.json`](../schema/intel.v1.json). The hosted read-only static endpoint is `https://jacqueskang.github.io/ashline/intel/v1/models.json` (updated daily across active text models from **OpenAI, Anthropic, Google, DeepSeek, xAI, and Mistral**, with human-curated Tier 1/Tier 2 rules, cross-source checks, and circuit breakers); the embedded offline fallback snapshot lives at `cli/internal/intel/snapshot.v1.json` and is compiled into the binary.

Load priority and fail-open behavior:

1. `--intel <file>`: strict local load, zero network access.
2. Fresh local cache (`$ASHLINE_CACHE_DIR/intel.v1.json` or `os.UserCacheDir()/ashline/intel.v1.json`, TTL 24h) when `--refresh-intel` is not set.
3. `--offline`: stale valid cache if present, otherwise the embedded snapshot (zero network).
4. Single pull-only HTTP `GET` (3s timeout, 2 MiB max, `If-None-Match` ETag support, zero user/event data). On any network or validation failure, the CLI prints one concise warning to `stderr` and falls back to stale cache or the embedded snapshot.

Models absent from the pack (even after normalizing snapshot suffixes such as `-YYYY-MM-DD`, `-YYYYMMDD`, or `-latest` and gateway prefixes such as `openai/` or `openrouter/openai/`) display `n/a` and are listed under `Unpriced models`. Original `model` strings on event records are never mutated.

## Deterministic Optimization Rules

All recommendations are computed locally with zero token usage:

- **Tier 1 (zero quality risk):**
  - `lossless_upgrade` — same-provider drop-in replacement that is strictly cheaper on observed tokens.
  - `prompt_caching` — groups with `>= 10` calls, avg `tokens_in >= 1000`, and `< 20%` cache hit rate (estimates savings using a conservative 50% cacheable-prefix assumption).
  - `cache_write_overhead` — groups with `>= 10` calls where cache-write premiums exceed observed cache-read savings by `>= $1.00`.
  - `excessive_retries` — groups with `>= 10` calls and either `>= 5` retries at a `>= 15%` retry rate or `>= 5` failed calls at a `>= 5%` error rate; reports estimated cost only for failed calls with priced token usage.
  - `batch_api` — groups with `>= 50` calls, `< 50%` streaming calls, `>= $0.10` estimated spend, and Batch API support (`supported_apis`, when provided, must include `batch`).
- **Tier 2 (verify quality first):**
  - `downgrade_candidate` — `flagship` / `mid` groups with `>= 10` calls, avg `tokens_out <= 300`, and a lower-tier candidate saving `>= 30%`.

## Tests & Checks

```bash
cd cli
test -z "$(gofmt -l .)"
go vet ./...
go test -race -v ./...
```
