# Ashline

**Local-first AI cost attribution and optimization — see which feature burns your budget, and get savings advice backed by daily-updated LLM market pricing and upgrade paths.**

**Zero payload** · **Zero proxy** · **Local-first** · **Apache-2.0**

[Interactive Demo](https://jacqueskang.github.io/ashline/) · [PyPI](https://pypi.org/project/ashline/) · [Daily Model Pricing JSON](https://jacqueskang.github.io/ashline/intel/v1/models.json) · [Releases](https://github.com/jacqueskang/ashline/releases)

```text
Ashline Cost Attribution  |  2026-12-17 02:05Z .. 2026-12-23 21:57Z
Source: examples/demo.jsonl  |  Grouped by: feature  |  Currency: USD
Intel: 2026-12-23.2 (embedded)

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

Recommendations
  [Tier 1] Consider Batch API for refund-triage / gpt-4o-2024-08-06 (est. save $13.86 / 50.0%)
           126 calls (94% non-streaming, $27.72 est. spend). If this workload is asynchronous / non-interactive, Batch API applies a 50% discount (~$13.86 savings).
  [Tier 1] Enable prompt caching for refund-triage / gpt-4o-2024-08-06 (est. save $6.79 / 24.5%)
           126 calls averaging 88016 input tokens with only 1.0% cache hit rate. Assuming 50% of prompt prefix is cacheable (conservative estimate), caching saves ~$6.79.
  [Tier 1] Switch gpt-4o-2024-08-06 → gpt-4.1 (lossless upgrade) (est. save $5.60 / 20.2%)
           126 calls on gpt-4o-2024-08-06 cost $27.72 vs $22.12 on gpt-4.1, saving $5.60 (20.2%) with same-provider upgrade parity.
  [Tier 1] Switch openai/gpt-4o → gpt-4.1 (lossless upgrade) (est. save $0.23 / 20.0%)
           9 calls on openai/gpt-4o cost $1.13 vs $0.91 on gpt-4.1, saving $0.23 (20.0%) with same-provider upgrade parity.
  [Tier 1] Investigate failures & retries on refund-triage / gpt-4o-2024-08-06
           8 errors, 3 timeouts (8.7% failure rate), and 16 total retries across 126 calls; fixing transient errors eliminates wasted spend with zero quality risk.
  [Tier 2] Candidate: downgrade gpt-4o-2024-08-06 → gpt-4o-mini (verify quality first) (est. save $26.06 / 94.0%)
           126 calls averaging 111 output tokens on gpt-4o-2024-08-06 ($27.72). Switching to gpt-4o-mini ($1.66) could save $26.06 (94.0%); run a quality evaluation on your own samples before switching.
```

> **Status:** Phase 1 (`v0.2.3`). No account, no API key, no outbound telemetry, and no prompts/responses leave your machine.

## Try It in 5 Seconds (No API Key Required)

Install the standalone Go CLI with one line (checksum-verified from [GitHub Releases](https://github.com/jacqueskang/ashline/releases)) and run it against the bundled 7-day zero-payload demo log:

```bash
# Install the Go CLI binary (Linux / macOS, SHA-256 verified)
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/scripts/install.sh | sh

# Feature-level spend attribution + deterministic Tier 1 / Tier 2 suggestions (no repo clone needed)
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze -

# Export FinOps FOCUS 1.5 daily-rollup CSV
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze - --format focus
```

> Air-gapped or strict zero-egress environment? Append `--offline` to use the embedded model pricing snapshot. The CLI (`ashline`) and Python SDK (`pip install ashline`) are separate packages. Install the CLI for `ashline analyze` and the Python SDK inside your app.

## Add to Your App in 3 Steps

Install the Python thin SDK (Python `>= 3.10`, **zero mandatory runtime dependencies**):

```bash
pip install ashline
```

> **Agent frameworks:** Any framework that accepts a custom `OpenAI()` or `Anthropic()` client instance (for example PydanticAI, Instructor, OpenAI Agents SDK, or LangGraph) works natively — just pass `ashline.wrap(client)`.

### OpenAI (`chat.completions` & `responses`)

```python
from openai import OpenAI
import ashline

# 1. Wrap your official client (also supports AsyncOpenAI and custom base_url gateways)
client = ashline.wrap(OpenAI(), app_id="support-bot")

# 2. Scope attribution tags via contextvars (use `async with` for AsyncOpenAI)
with ashline.context(feature="refund-triage", session_id="sess_123"):
    resp = client.chat.completions.create(
        model="gpt-4.1-mini",
        messages=[{"role": "user", "content": "Hello"}],
    )
    resp2 = client.responses.create(
        model="gpt-4.1-mini",
        input="Classify this refund request.",
    )

# 3. Analyze local JSONL metadata (default: .ashline/events-YYYY-MM-DD.jsonl)
# $ ashline analyze
```

### Anthropic (`messages.create` & `messages.stream`)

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

### Google Gemini (`google-genai`)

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

### Mistral AI (`mistralai`)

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

### OpenAI-Compatible Providers & Native SDKs

`ashline.wrap()` automatically infers `provider` from `base_url` for DeepSeek, xAI, OpenRouter, and other OpenAI-compatible hosts. For any other native or custom client, use `ashline.record(...)`:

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

# Or emit metadata manually from any native/custom client
ashline.record(provider="mistral", model="mistral-5-nano", tokens_in=500, tokens_out=120)
```

See [`sdks/python/README.md`](sdks/python/README.md) and [`cli/README.md`](cli/README.md) for all flags, environment variables, and streaming/caching notes.

### Production Containers / Kubernetes

Emit metadata-only JSONL lines (tagged with `"ashline":"event.v1"`) to container `stdout` and pipe them straight into the CLI — no `grep` required:

```bash
# In your deployment env
ASHLINE_EXPORTER=stdout

# Analyze live or historical pod logs directly (ordinary app logs are ignored)
kubectl logs -l app=support-bot --since=24h | ashline analyze - --by app_id,feature,model
```

For multi-replica K8s, AWS Lambda, GCP Cloud Run, and OpenTelemetry Collector 30-day archive setups, see [`docs/production-recipes.md`](docs/production-recipes.md).

## Support Scope

**Current capabilities:**

- **Python SDK (`ashline`)**:
  - `openai.OpenAI` / `openai.AsyncOpenAI`: `chat.completions.create` and `responses.create` (sync/async, streaming & non-streaming, custom `base_url` gateways with automatic `provider` inference for Mistral, DeepSeek, xAI, Google Gemini, OpenRouter, etc.)
  - `anthropic.Anthropic` / `anthropic.AsyncAnthropic`: `messages.create` (sync/async, streaming & non-streaming) and `messages.stream` (sync/async context managers) with prompt cache read/write normalization
  - `google.genai.Client`: `models.generate_content` / `generate_content_stream` and `aio.models.generate_content` / `generate_content_stream` (thinking & cached token normalization)
  - `mistralai.Mistral`: `chat.complete` / `stream` and `chat.complete_async` / `stream_async` (`CompletionEvent.data` chunk handling)
  - `ashline.context(...)` (`contextvars`) attribution scopes, `ashline.record(...)` manual metadata helper, `"ashline": "event.v1"` unambiguous marker, and pluggable exporters (`file` UTC daily rotation, `stdout`/`stderr`, optional soft-import `otel` via `ashline[otel]`, and custom callable/`.emit()` hooks)
- **Go Core CLI (`ashline`)**:
  - Zero-daemon streaming `O(groups)` analyzer supporting multi-path recursive archive scanning, transparent gzip magic-byte decompression (files & `stdin`), automatic K8s CRI / Docker / CloudWatch (`DATA_MESSAGE`) / Firehose concatenated JSON / GCP log envelope unwrapping, read-only Ashline OTLP JSON (`resourceSpans` / `resourceLogs`) ingest, 128-bit `event_id` deduplication (`--no-dedupe`), `--since` / `--until` half-open `[since, until)` windows, multi-dimension `--by` (`feature`, `model`, `app_id`, `team`, `env`), `--format table|json|focus`, and `ashline prune --keep 30d [--dry-run]`
  - Accurate prompt cache read + write (`tokens_cache_write`) cost calculation and model snapshot/gateway-prefix normalization (e.g. `gpt-4o-2024-08-06`, `claude-sonnet-4-5-20250929`, `openai/gpt-4o`)
  - One-line SHA-256-verified installer (`scripts/install.sh`) for Linux & macOS
  - Pull-only daily model intelligence pack (`https://jacqueskang.github.io/ashline/intel/v1/models.json`, 24h TTL, ETag) — synced daily against the latest provider releases and pricing changes across **OpenAI, Anthropic, Google, DeepSeek, xAI, and Mistral** (active text models and curated upgrade/downgrade paths), keeping pricing and savings rules current without upgrading the CLI; also supports `--intel <file>`, `--offline`, `--refresh-intel`, and a compact embedded fallback snapshot (`18` OpenAI & Anthropic core models)
  - Deterministic, zero-token Tier 1 and Tier 2 optimization recommendations
- **Contracts, Recipes & Demo**:
  - `schema/event.v1.json` (with optional `"ashline": "event.v1"` marker), `schema/intel.v1.json` (JSON Schema Draft 2020-12), `intel/models.v1.json`, `docs/production-recipes.md`, and `examples/demo.jsonl`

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
| **Full Observability Platforms** (Langfuse, LangSmith, Phoenix) | Prompt debugging, traces, evals, dashboards | Captures prompt/response payloads and requires a backend/database |
| **Ashline** | Zero proxy, zero payload, local JSONL + single Go CLI, feature-level attribution, daily-updated market intel & savings rules, FOCUS 1.5 CSV | Metadata-only (not a prompt debugger or request router) |

## Daily LLM Market Intelligence & Free Pricing API

LLM pricing and model lineups change every week. Ashline's CLI automatically pulls a lightweight, read-only daily intelligence pack synced against the latest provider releases and pricing changes across **OpenAI, Anthropic, Google, DeepSeek, xAI, and Mistral** (active text models, curated upgrade/downgrade paths, prompt caching rates, and Batch API discounts) — so your cost breakdown and savings advice stay current **without upgrading the CLI** (or pass `--offline` for strict zero-egress runs).

The same zero-auth static JSON feed is free to consume directly:

```bash
curl -s https://jacqueskang.github.io/ashline/intel/v1/models.json | head
```

## Repository Layout

| Path | Description |
| --- | --- |
| [`schema/`](schema/) | Unified metadata contracts (`event.v1.json`, `intel.v1.json`) and valid/invalid JSONL fixtures |
| [`intel/`](intel/) | Versioned pull-only model intelligence snapshots (`models.v1.json`) |
| [`examples/`](examples/) | Zero-payload sample event logs (`demo.jsonl`) for instant local tryouts |
| [`cli/`](cli/) | Go core CLI — local analyzer, pull-only intel cache, deterministic Tier 1/2 rules, FOCUS 1.5 CSV export |
| [`sdks/python/`](sdks/python/) | Python thin SDK — context-scoped LLM call metadata probe |
| [`docs/`](docs/) | Static landing page, production deployment recipes (K8s, Lambda, Cloud Run, Azure, OTel), and SEO files |
| [`scripts/`](scripts/) | Lightweight repository verification scripts |
| [`.github/`](.github/) | GitHub Actions CI and release workflows |

## Documentation & Verify Locally

- [docs/production-recipes.md](docs/production-recipes.md) — Production deployment recipes (K8s Fluent Bit, AWS Lambda Firehose, GCP Cloud Run, Azure, OTel Collector)
- [CHANGELOG.md](CHANGELOG.md) — Release history (Keep a Changelog + SemVer)
- [CONTRIBUTING.md](CONTRIBUTING.md) — Local test commands, commit conventions, and PR guidelines
- [SECURITY.md](SECURITY.md) — Zero-payload security guarantees and private vulnerability reporting

```bash
pip install jsonschema
python3 scripts/validate_schema.py
```

The script validates `schema/event.v1.json` (fixtures + `examples/demo.jsonl`), `schema/intel.v1.json`, and `intel/models.v1.json` (including referential integrity for `lossless_replacement` and `downgrade_candidates`).

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
