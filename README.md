# Ashline

**Know where your AI bill goes — and get concrete ways to cut it.**

Ashline tracks LLM spend by feature and uses **daily-updated AI market data** (model prices, new releases, retirements, and cloud discounts) to tell you what to switch or tune — **without ever seeing your prompts, responses, or API keys.**

**Cost Attribution** · **Market-Aware Savings Advice** · **Zero-SDK OTel** · **Zero Prompts Sent** · **Zero Proxy** · **Apache-2.0**

[Try Savings Simulator](https://jacqueskang.github.io/ashline/models/) · [Compare Models](https://jacqueskang.github.io/ashline/compare/) · [Website](https://jacqueskang.github.io/ashline/) · [PyPI](https://pypi.org/project/ashline/) · [Daily Pricing JSON](https://jacqueskang.github.io/ashline/intel/v1/models.json) · [Releases](https://github.com/jacqueskang/ashline/releases)

## Why Ashline?

- **Estimate LLM spend by feature** — Use observed token usage and public model rates to see whether *Contract Review* or *Support Bot* accounts for more of your estimated spend.
- **Get savings advice, not just charts** — Most tools only show *what you spent yesterday*. Ashline compares your usage against **daily-updated market intelligence** to tell you *what to change today* — split into **safe quick wins** and **ideas to test first**.
- **Reuse your existing GenAI telemetry** — Already exporting standard OpenTelemetry `gen_ai.*` spans or logs? Scan the existing OTLP JSON with the CLI, with no app code changes or Ashline SDK to add.
- **Keep analysis local** — The CLI analyzes telemetry on your machine and may download public model rates. Use `--offline` to disable its network requests.

```text
Ashline Cost Attribution  |  2026-12-17 02:05Z .. 2026-12-23 21:57Z
Source: examples/demo.jsonl  |  Grouped by: feature  |  Currency: USD
Intel: 2026-12-29 (cached)

FEATURE           CALLS    TOKENS (IN/OUT)   CACHED   EST. COST    SHARE
------------------------------------------------------------------------
contract-review     136   15.83M / 840.40K      63%     $172.60    66.6%
doc-summary         105   18.37M / 887.69K      66%      $36.66    14.1%
refund-triage       126    11.09M / 13.93K       1%      $27.72    10.7%
(unattributed)       31    2.75M / 117.81K      24%      $21.61     8.3%
rag-search           56     2.85M / 74.80K      69%       $0.67     0.3%
------------------------------------------------------------------------
TOTAL               454     50.89M / 1.93M      49%     $259.26   100.0%

Summary
  Calls: 454 (errors: 8, timeouts: 3)  |  Unattributed: 8.3% ($21.61)

Tier 1 recommendations (safe quick wins)
FEATURE          ACTION                                                                       EST. SAVINGS
----------------------------------------------------------------------------------------------------------
contract-review  [ASH101] Switch claude-opus-4-1-20250805 → claude-opus-5-6              -$128.57 (-49.6%)
refund-triage    [ASH105] Consider Batch API (gpt-4o-2024-08-06)                           -$13.86 (-5.3%)
doc-summary      [ASH101] Switch claude-3-5-sonnet-20241022 → claude-sonnet-5-6            -$13.44 (-5.2%)
(unattributed)   [ASH101] Switch claude-opus-4-1-20250805 → claude-opus-5-6                -$12.59 (-4.9%)
refund-triage    [ASH103] Enable prompt caching (gpt-4o-2024-08-06)                         -$6.79 (-2.6%)
refund-triage    [ASH101] Switch gpt-4o-2024-08-06 → gpt-4.1                                -$5.60 (-2.2%)
(unattributed)   [ASH101] Switch claude-sonnet-4-5-20250929 → claude-sonnet-5-6             -$1.17 (-0.4%)
rag-search       [ASH105] Consider Batch API (gpt-4.1-mini-2025-04-14)                      -$0.34 (-0.1%)
(unattributed)   [ASH101] Switch openai/gpt-4o → openrouter/gpt-4.1                         -$0.23 (-0.1%)
rag-search       [ASH102] Migrate deprecated model gpt-4.1-mini-2025-04-14                      Deprecated
refund-triage    [ASH107] Investigate excessive retries or failures (gpt-4o-2024-08-06)        Reliability

Tier 2 recommendations (verify quality first)
FEATURE        ACTION                                                  EST. SAVINGS
-----------------------------------------------------------------------------------
refund-triage  [ASH201] Downgrade gpt-4o-2024-08-06 → gpt-4o-mini  -$26.06 (-10.1%)

Tip: use --format json for full details · --ignore ASH105,ASH201 to hide rules
```

> **Status:** Phase 1 (`v0.5.1`). No account, no API key, no outbound telemetry, and no prompts/responses leave your machine.

## What Ashline Finds for You

Ashline estimates spend from observed usage and daily-updated public model rates. The estimate can differ from provider invoices, especially for negotiated prices, usage gaps, or models without a matching hosting rate.

**Optimization opportunities to check first**

- **Newer models at lower or equal public rates** — finds same-provider candidates with compatible capabilities. Verify output quality on your own samples before switching.
- **Prompt caching opportunities** — uses token lengths and observed cache hits to estimate potential savings. Check whether your workload has reusable prefixes. Ashline also flags cache writes that cost more than they save.
- **Batch API discounts** — flags candidates based on call volume and streaming rate. Confirm that the workload can tolerate asynchronous completion.
- **Hidden long-context price jumps** — catches requests crossing 200K+ token thresholds where per-token rates jump sharply.
- **Retiring models & wasted retries** — warns before a model is shut down and highlights failed/retried calls burning budget.

**Bigger Savings to Test First (verify quality on your samples)**

- **Overthinking reasoning models** — flags models spending most of their output on hidden thinking tokens where lowering effort cuts spend.
- **Smaller, cheaper models** — recommends lower-tier models that still support what your feature actually uses (tools, structured output, context length).
- **Cheaper cloud hosting** — compares the same model across direct APIs and cloud hosts (Bedrock, Vertex AI, Azure, DeepInfra, Together AI, etc.).

<details>
<summary><strong>Technical details: all 10 local rules &amp; policy flags</strong></summary>

Every rule runs deterministically on your machine with zero LLM calls and zero prompt inspection. Suppress intentional rules with `--ignore ASH105,ASH203` (or by `rule_id`). See [`docs/rules.md`](docs/rules.md) for full details.

| Code | Tier | Rule ID | What It Checks |
| --- | --- | --- | --- |
| [`ASH101`](docs/rules.md#ash101--lossless_upgrade) | **Tier 1** | `lossless_upgrade` | Cheaper or same-price newer drop-in model on the same provider |
| [`ASH102`](docs/rules.md#ash102--deprecated_model) | **Tier 1** | `deprecated_model` | Active traffic on deprecated models with retirement dates & replacement targets |
| [`ASH103`](docs/rules.md#ash103--prompt_caching) | **Tier 1** | `prompt_caching` | Uncached repeatable prefixes (respects per-model `min_cache_tokens`) |
| [`ASH104`](docs/rules.md#ash104--cache_write_overhead) | **Tier 1** | `cache_write_overhead` | Workloads where prompt cache writes cost more than cache reads save |
| [`ASH105`](docs/rules.md#ash105--batch_api) | **Tier 1** | `batch_api` | Non-streaming async workloads eligible for provider Batch discounts |
| [`ASH106`](docs/rules.md#ash106--long_context_tier_cliff) | **Tier 1** | `long_context_tier_cliff` | Requests crossing per-model long-context pricing thresholds (e.g., >200K input tokens) |
| [`ASH107`](docs/rules.md#ash107--excessive_retries) | **Tier 1** | `excessive_retries` | High retry or failure rates wasting token budget |
| [`ASH201`](docs/rules.md#ash201--downgrade_candidate) | **Tier 2** | `downgrade_candidate` | Lower-tier candidates checked against tool calling, JSON Schema, and context needs |
| [`ASH202`](docs/rules.md#ash202--overthinking_effort) | **Tier 2** | `overthinking_effort` | Reasoning models spending >50% of output on hidden thinking tokens |
| [`ASH203`](docs/rules.md#ash203--cross_provider_switch) | **Tier 2** | `cross_provider_switch` | Cheaper hosting for the same canonical model (`--exclude-providers`) |

</details>

### Always Up to Date With the AI Market

- **Auto-updated daily, zero CLI upgrades** — the CLI pulls a tiny read-only daily price & model list covering direct providers (OpenAI, Anthropic, Google, DeepSeek, xAI, Mistral, Moonshot AI) and cloud hosts (Bedrock, Vertex AI, Microsoft Foundry / Azure, DeepInfra, Together AI, Fireworks, Groq, OpenRouter). Pass `--offline` in air-gapped environments.
- **No-install browser tools** — non-engineers and teams can preview savings right now in the [**Savings Simulator**](https://jacqueskang.github.io/ashline/models/) or [**Model Compare**](https://jacqueskang.github.io/ashline/compare/) (same local engine running in your browser).
- **Free public pricing feed** — use our daily-updated static JSON directly with zero auth: `curl -s https://jacqueskang.github.io/ashline/intel/v1/models.json | head`

## How It Works (in 10 Seconds)

Choose either of two ways to provide usage metadata. Both feed the same standalone CLI and its local cost analysis:

1. **Already exporting standard OpenTelemetry `gen_ai.*` spans or logs?** Scan the existing OTLP JSON export directly — no app code changes or Ashline SDK required:

   ```bash
   ashline analyze ./otel-traces.json.gz --otel-genai --by feature,model
   ```

   Ashline reads newline-delimited OTLP JSON with recognized `gen_ai.*` provider, model, and token attributes. Use `--by app_id,model` for service-level totals or `--otel-feature-attr app.feature` to map a custom span attribute. See the [sample export and Collector recipe](docs/production-recipes.md#zero-sdk-scanning-of-standard-gen_ai-otel-exports---otel-genai).

   Enable `--otel-genai` for exports that cover calls outside the Ashline SDK to avoid counting the same calls twice. Ashline excludes prompt and completion content from reports.
2. **No existing GenAI OTel data?** Add the optional Python SDK. Your app still calls the LLM directly (OpenAI, Anthropic, Gemini, Mistral, etc.) — no proxy in between. The SDK writes metadata only (model name, token counts, latency, and your `feature` label; never prompts or responses) to a local file (`.ashline/events-YYYY-MM-DD.jsonl`) or `stdout`.
3. **Run `ashline analyze`** to pair either input with the daily-updated model intelligence pack — producing feature-level cost attribution, Tier 1 / Tier 2 savings recommendations, and FinOps FOCUS 1.5 exports.

## Try It in 5 Seconds (No API Key Required)

Install the standalone CLI and test it against the bundled 7-day sample log — or preview recommendations instantly with zero install in the [**Savings Simulator**](https://jacqueskang.github.io/ashline/models/).

```bash
# Install the Go CLI binary (Linux / macOS, SHA-256 verified)
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/scripts/install.sh | sh

# Feature-level spend attribution + savings tips (no repo clone needed)
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze -

# Export FinOps FOCUS 1.5 daily-rollup CSV
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze - --format focus
```

> **CLI vs Python SDK:** The CLI (`ashline`) is a standalone binary that *reads* log files and prints reports. The Python package (`pip install ashline`) is a tiny library you install *inside your app* to record token metadata. Use `--offline` with the CLI in air-gapped environments to use the embedded pricing snapshot.

## Add to Your App in 3 Steps

### Step 1: Install the Python SDK

Requires Python `>= 3.10`, **zero runtime dependencies**:

```bash
pip install ashline
```

### Step 2: Pick how you call LLMs

| How your app calls LLMs | What to use |
| --- | --- |
| You create `OpenAI()`, `Anthropic()`, `genai.Client()`, or `Mistral()` directly | `ashline.wrap(client)` |
| You use **LangChain**, **Microsoft Agent Framework (MAF)**, **LlamaIndex**, or create clients in many files | `ashline.instrument(...)` |
| You use raw `httpx` or a custom internal gateway | `ashline.record(...)` |

#### Option A: Direct SDK (`ashline.wrap`) — simplest for most apps

```python
from openai import OpenAI
import ashline

# 1. Wrap your client once (also works with AsyncOpenAI and custom base_url)
client = ashline.wrap(OpenAI(), app_id="support-bot")

# 2. Label the feature around your LLM calls (use `async with` for async code)
with ashline.context(feature="refund-triage", session_id="sess_123"):
    resp = client.chat.completions.create(
        model="gpt-4.1-mini",
        messages=[{"role": "user", "content": "Hello"}],
    )
```

Every LLM call inside the `with ashline.context(...)` block is automatically tagged with `feature="refund-triage"`.

#### Option B: Frameworks & Multi-Client Apps (`ashline.instrument`)

When a framework like LangChain creates the OpenAI/Anthropic client inside its own code, you don't have a client object to pass to `wrap()`. Call `ashline.instrument(...)` once at app startup instead:

```python
import ashline
from langchain_openai import ChatOpenAI

# Auto-instruments installed SDKs (or pass "openai" to scope); undo with uninstrument()
ashline.instrument(app_id="support-agent")

# Set stream_usage=True so OpenAI streaming responses include final token counts
llm = ChatOpenAI(model="gpt-4.1-mini", stream_usage=True)

with ashline.context(feature="refund-reply", session_id="sess_123"):
    resp = llm.invoke("Draft a concise refund confirmation.")
```

> Using **LangChain callbacks**, **Microsoft Agent Framework (MAF)**, or raw **`httpx`**? See copy-paste examples in [`docs/framework-recipes.md`](docs/framework-recipes.md).

<details>
<summary><strong>More provider examples (Anthropic, Gemini, Mistral, DeepSeek/OpenRouter, custom SDKs)</strong></summary>

#### Anthropic (`messages.create` & `messages.stream`)

```python
import anthropic
import ashline

client = ashline.wrap(anthropic.Anthropic(), app_id="support-bot")

with ashline.context(feature="doc-summary", session_id="sess_456"):
    msg = client.messages.create(
        model="claude-sonnet-4-5",
        max_tokens=512,
        messages=[{"role": "user", "content": "Summarize this policy."}],
    )
    with client.messages.stream(
        model="claude-sonnet-4-5",
        max_tokens=512,
        messages=[{"role": "user", "content": "List key exceptions."}],
    ) as stream:
        for text in stream.text_stream:
            pass
```

#### Google Gemini (`google-genai`)

```python
from google import genai
import ashline

client = ashline.wrap(genai.Client(), app_id="support-bot")

with ashline.context(feature="gemini-summary", session_id="sess_789"):
    resp = client.models.generate_content(
        model="gemini-2.5-flash",
        contents="Summarize this policy.",
    )
```

#### Mistral AI (`mistralai`)

```python
from mistralai import Mistral
import ashline

client = ashline.wrap(Mistral(api_key="..."), app_id="support-bot")

with ashline.context(feature="fast-triage"):
    resp = client.chat.complete(
        model="mistral-5-nano",
        messages=[{"role": "user", "content": "Classify this ticket."}],
    )
```

#### OpenAI-Compatible Providers & Custom SDKs (`base_url` / `ashline.record`)

`ashline.wrap()` automatically detects `provider` from `base_url` for DeepSeek, xAI, OpenRouter, Mistral, and other OpenAI-compatible endpoints. For any other client, record token counts manually with `ashline.record(...)`:

```python
from openai import OpenAI
import ashline

# Auto-detected as provider="mistral"
client = ashline.wrap(OpenAI(api_key="...", base_url="https://api.mistral.ai/v1"))

with ashline.context(feature="fast-triage"):
    resp = client.chat.completions.create(
        model="mistral-5-nano",
        messages=[{"role": "user", "content": "Classify this ticket."}],
    )

# Or record metadata manually from any custom HTTP client or gateway
ashline.record(provider="mistral", model="mistral-5-nano", tokens_in=500, tokens_out=120)
```

</details>

### Step 3: See your costs

By default, the SDK writes daily logs to `.ashline/events-YYYY-MM-DD.jsonl` in your current directory. Run the CLI from the same directory:

```bash
# Breakdown by feature + savings tips
ashline analyze

# Group by multiple dimensions
ashline analyze --by feature,model

# Export FOCUS 1.5 CSV for FinOps / spreadsheets
ashline analyze --format focus > costs.csv
```

See [`sdks/python/README.md`](sdks/python/README.md) and [`cli/README.md`](cli/README.md) for all flags, environment variables, and streaming/caching notes.

### Production Containers / Kubernetes

In containers, log metadata lines to `stdout` instead of a local file and pipe them straight into the CLI (ordinary app logs are automatically ignored):

```bash
# 1. Set in your deployment env
ASHLINE_EXPORTER=stdout

# 2. Analyze live or recent pod logs
kubectl logs -l app=support-bot --since=24h | ashline analyze - --by app_id,feature,model
```

For multi-replica K8s, AWS Lambda, GCP Cloud Run, Azure, and OpenTelemetry Collector 30-day archive setups, see [`docs/production-recipes.md`](docs/production-recipes.md).

## Support Scope

**Python SDK (`pip install ashline`):**
- **OpenAI (`openai`)**: `chat.completions` and `responses` (`create` & `stream`, sync/async, streaming & non-streaming) + automatic `provider` detection from `base_url` (Mistral, DeepSeek, xAI, Gemini, OpenRouter, etc.)
- **Anthropic (`anthropic`)**: `messages.create` & `messages.stream` (sync/async) with prompt cache read/write normalization
- **Google Gemini (`google-genai`)**: `models.generate_content` / `generate_content_stream` and `aio.models.*` (thinking & cached token normalization)
- **Mistral (`mistralai`)**: `chat.complete` / `stream` and `complete_async` / `stream_async`
- **APIs**: `wrap(client)`, `instrument()` / `uninstrument()`, `context(...)` (`contextvars`), and `record(...)` (strict zero-payload)
- **Exporters**: `file` (daily UTC rotation), `stdout`, `stderr`, optional `otel` (`pip install "ashline[otel]"`), and custom Python callbacks

**Go Core CLI (`ashline`):**
- **Ingest**: Recursive directory scan, auto gzip decompression, K8s / Docker / CloudWatch / Firehose / GCP log envelope unwrapping, read-only Ashline OTLP JSON, and opt-in third-party standard `gen_ai.*` OTLP span/log scanning (`--otel-genai`)
- **Analysis**: `O(groups)` streaming aggregation, `event_id` deduplication, `--since` / `--until` time windows, `--by feature,model,app_id,team,env`, and `--format table|json|focus`
- **Pricing & Optimization**: Prompt cache read/write cost calculation, 10 deterministic Tier 1 / Tier 2 savings rules, `ashline.toml` project config (`--config`), `--ignore` and `--exclude-providers` controls, and a pull-only daily model intelligence pack (with `--offline` embedded snapshot fallback)
- **Browser Tools**: Zero-install [**Savings Simulator**](https://jacqueskang.github.io/ashline/models/) and [**Model Compare**](https://jacqueskang.github.io/ashline/compare/) powered by the same Go engine compiled to WebAssembly
- **Install**: One-line SHA-256-verified installer (`scripts/install.sh`) for Linux & macOS

**Roadmap & Feedback:**

Need a TypeScript/Node SDK, additional providers, or real-bill reconciliation? Open an issue in [GitHub Issues](https://github.com/jacqueskang/ashline/issues) to help prioritize what ships next.

## Core Principles

- **Zero payload:** Strictly excludes prompts, responses, headers, and API keys.
- **Zero proxy:** LLM calls go directly to your provider; no online proxy sits in the critical path.
- **Local-first:** No account or outbound telemetry required by default.

## How Ashline Compares

| Category | Strengths | Trade-off |
| --- | --- | --- |
| **LLM Proxies / Gateways** (LiteLLM, Helicone, Portkey) | Routing, retries, rate limits, spend caps | Traffic and API keys flow through an online proxy hop |
| **Full Observability Platforms** (Langfuse, LangSmith, Phoenix) | Prompt debugging, traces, evals, dashboards ("what you spent") | Captures prompt/response payloads, requires a backend/database, and focuses on tracing over market-aware optimization |
| **Ashline** | Zero proxy, zero payload, existing `gen_ai.*` OTel or local JSONL + single Go CLI, feature-level attribution **plus** a daily market-intelligence recommendation engine ("what to change next"), FOCUS 1.5 CSV | Metadata-only (not a prompt debugger or request router) |

## Repository Layout

| Path | Description |
| --- | --- |
| [`schema/`](schema/) | Unified metadata contracts (`event.v1.json`, `intel.v1.json`) and valid/invalid JSONL fixtures |
| [`examples/`](examples/) | Zero-payload sample event logs (`demo.jsonl`) for instant local tryouts |
| [`cli/`](cli/) | Go core CLI — local analyzer, pull-only intel cache, deterministic Tier 1/2 rules, FOCUS 1.5 CSV export |
| [`sdks/python/`](sdks/python/) | Python thin SDK — context-scoped LLM call metadata probe |
| [`docs/`](docs/) | Static landing page, daily-updated `intel/v1/models.json` feed, framework & production recipes, and SEO files |
| [`scripts/`](scripts/) | Lightweight repository verification scripts |
| [`.github/`](.github/) | GitHub Actions CI and release workflows |

## Documentation & Verify Locally

- [docs/rules.md](docs/rules.md) — Complete reference for all 10 deterministic recommendation rules (`ASH101`–`ASH203`)
- [docs/framework-recipes.md](docs/framework-recipes.md) — LangChain, Microsoft Agent Framework (MAF), and custom `ashline.record(...)` recipes
- [docs/production-recipes.md](docs/production-recipes.md) — Production deployment recipes (K8s Fluent Bit, AWS Lambda Firehose, GCP Cloud Run, Azure, OTel Collector)
- [CHANGELOG.md](CHANGELOG.md) — Release history (Keep a Changelog + SemVer)
- [CONTRIBUTING.md](CONTRIBUTING.md) — Local test commands, commit conventions, and PR guidelines
- [SECURITY.md](SECURITY.md) — Zero-payload security guarantees and private vulnerability reporting

```bash
pip install jsonschema
python3 scripts/validate_schema.py
```

The script validates `schema/event.v1.json` (fixtures + `examples/demo.jsonl`), `schema/intel.v1.json`, and `cli/internal/intel/snapshot.v1.json` (including referential integrity for `lossless_replacement` and `downgrade_candidates`).

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
