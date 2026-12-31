# Ashline CLI (Go)

Ashline estimates costs of observed GenAI model calls and reports deterministic savings suggestions. It runs locally as a standalone Go binary on OTLP/HTTP Protobuf traces or OTLP JSON trace exports.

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

## Usage

```bash
ashline analyze <path...|-> [--by <dims>] [--format table|json|focus] [--since <range>] [--until <range>] [--provider-fallback <provider>] [intel flags]
ashline capture [--port <port>] [--by <dims>] [--format table|json|focus] [--provider-fallback <provider>] [intel flags]
ashline version
ashline help
```

### Flags & Arguments

| Option | Default | Description |
| --- | --- | --- |
| `<path...\|->` | Required | OTLP JSON trace files, directories scanned recursively, gzip archives, or `-` for stdin. Each line contains a complete `resourceSpans` object. |
| `--config <file>` | `./ashline.toml` *(if present)* | Path to a TOML project config file. CLI flags always override config values. |
| `--by` | `app_id,model` | Comma-separated dimensions: `app_id` (Resource `service.name`), `model` (GenAI model and provider), `agent` (model-call span `gen_ai.agent.name`), and `env` (Resource `deployment.environment.name`). FOCUS uses fixed daily groups. |
| `--format` | `table` | Output format: `table` (ASCII summary), `json` (structured report), or `focus` (FinOps FOCUS 1.5 daily-rollup CSV). |
| `--since <range>` | *(unset)* | Include only events on/after relative window (`7d`, `24h`) or UTC date/timestamp (`YYYY-MM-DD`, RFC 3339). |
| `--until <range>` | *(unset)* | Exclude events on/after range (half-open `[since, until)` window). |
| `--provider-fallback <provider>` | *(unset)* | Use this provider for calls that still have no provider after checking their parent spans. |
| `--intel <file>` | *(unset)* | Load model intelligence pack strictly from a local JSON file (zero network). |
| `--offline` | `false` | Disable network requests; prefer local cache over embedded snapshot. |
| `--refresh-intel` | `false` | Bypass the 24-hour cache TTL and check upstream for an updated pack (override URL via `ASHLINE_INTEL_URL`). |

### Configuration (`ashline.toml`)

Keep team-wide defaults in a git-tracked `ashline.toml` (auto-loaded from the current directory, or passed via `--config <file>`). Unknown keys are rejected to catch typos early, and CLI flags always win over config values:

```toml
# Persistent rule suppressions and provider policies
ignore = ["ASH105"]
exclude_providers = ["deepseek", "xai"]
# provider_fallback = "azure"

# Optional air-gapped intel settings
offline = false
# intel = "./models.json"
```

Set `provider_fallback` when traces omit the provider and the project uses a known provider. An explicit `--provider-fallback` overrides it for one run. Pass `--provider-fallback=""` to clear the project default for that run.

### Exit Codes

- `0` — Success (including empty input or files where all lines were skipped)
- `1` — I/O or runtime error (for example, missing input file or invalid `--intel` file)
- `2` — Invalid command, argument, or flag

### Examples

Run from the `cli/` directory after building `./ashline`.

```bash
# Group observed usage by service and model
./ashline analyze ../examples/demo-otlp.jsonl

# Group by agent/workflow using gen_ai.agent.name on the model-call span
./ashline analyze ../examples/demo-otlp.jsonl --by agent,model

# Use a fixed price pack or pipe a gzip export
./ashline analyze ../examples/genai-otlp.jsonl --intel ../docs/intel/v1/models.json --format json
gzip -dc ./otel-traces.jsonl.gz | ./ashline analyze -

# Export deterministic FOCUS 1.5 daily rollups
./ashline analyze ../examples/demo-otlp.jsonl --format focus > focus.csv
```

The estimate covers observed spans with valid provider, model, and usage fields. Sampling and missing token counts affect coverage. Calls without an agent name on the model-call span still count in service reports and appear as `(unnamed)` when grouped by agent.

See the [production recipes](../docs/production-recipes.md) for export configuration and [Python setup](../docs/framework-recipes.md) for official instrumentation. CLI v0.6.0 uses standard GenAI spans by default. For historical Ashline SDK JSONL or marked OTLP events, continue using [v0.5.1](https://github.com/jacqueskang/ashline/releases/tag/v0.5.1).

## Capture Local Traces

Start Ashline in one terminal:

```bash
ashline capture --port 14318
```

Ashline prints its receiver URL when it starts. Your app's exporter sends traces to Ashline. Set the exporter protocol and copy the full receiver URL, including `/v1/traces`, into the endpoint setting:

```bash
export OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/protobuf
export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:14318/v1/traces
```

Start the app and run a few model calls. Exit the app or flush its exporter, then press **Ctrl+C** in the Ashline terminal to write the final report to stdout.

If you choose another port, update both `--port` and the exporter URL. Capture listens on `127.0.0.1`. Each OTLP batch can contain up to 4 MiB after decompression. Gzip is supported.

Progress and diagnostics go to stderr. Capture confirms when traces arrive and updates the count of spans with token usage. The final report resolves attribution across batches and deduplicates calls. If a provider fallback was used, capture reports how many calls it supplied a provider for. Use `--format json` or `--format focus` to redirect the final report to a file. Grouping, report options, and `ashline.toml` defaults are shared with `analyze`. Capture uses all spans it receives during the session.

If the report is empty, the capture diagnostic indicates whether traces arrived, whether they included GenAI model-call spans, and whether those spans had usable token counts and attribution. Raw spans are never saved. Use the [production recipes](../docs/production-recipes.md) to analyze exports from an existing telemetry pipeline.

### Codex CLI

In `~/.codex/config.toml`, set the trace exporter’s `endpoint` to **Ashline’s receiver URL** before starting a new Codex session. Codex sends its traces to that address. This configuration matches `ashline capture --port 14318`:

```toml
[otel]
log_user_prompt = false

[otel.trace_exporter.otlp-http]
endpoint = "http://127.0.0.1:14318/v1/traces"
protocol = "binary"
```

If your Codex spans omit the provider and your session uses OpenAI directly, start capture with `ashline capture --port 14318 --provider-fallback openai`. For a different provider, pass its provider ID.

## FOCUS 1.5 CSV Export (`--format focus`)

Aggregates valid events by `(UTC Day, app_id, agent, env, provider, model)` and writes RFC 4180 CSV sorted ascending by `(ChargePeriodStart, ServiceProviderName, SkuId, ResourceName, Tags)`. Empty input still emits the header row and exits `0`. Diagnostics use stderr.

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
| `BilledCost` | Always empty (`""`) for local estimates. |
| `EffectiveCost` | Estimated USD formatted to 6 decimal places when priced (`""` when fully unpriced; priced subtotal when `partial`). |
| `ConsumedQuantity` | `tokens_in + tokens_out`. |
| `ConsumedUnit` | `"Tokens"`. |
| `Tags` | Deterministic JSON object with non-empty tags in fixed key order: `app_id`, `agent`, `env`. |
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

Models absent from the pack (even after normalizing snapshot suffixes such as `-YYYY-MM-DD`, `-YYYYMMDD`, or `-latest` and gateway prefixes such as `openai/` or `openrouter/openai/`) display `n/a` and are listed under `Unpriced models`. Reports keep the original model identifier from each observed span.

## Deterministic Optimization Rules

The cost table groups usage by the dimensions selected with `--by`. For example, `--by app_id` shows one total per service. Recommendation tables keep those columns in the same order and add `MODEL` and `PROVIDER` when the cost table omits them. Rules evaluate each provider and model separately inside each group. Estimates use observed usage and public model prices. Before applying a model switch, verify application quality and any capabilities absent from the telemetry. See the [rules reference](../docs/rules.md) for thresholds and data requirements.

## Tests & Checks

```bash
cd cli
test -z "$(gofmt -l .)"
go vet ./...
go test -race -v ./...
```
