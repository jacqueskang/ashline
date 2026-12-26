# Ashline Python SDK

Thin, metadata-only Python probe for [Ashline](https://github.com/jacqueskang/ashline).

- **Zero mandatory runtime dependencies** (stdlib only; Python `>= 3.10`)
- **Zero payload capture** (never reads, caches, or emits prompts, responses, headers, or API keys)
- **Zero outbound network calls by default** (pluggable `file`, `stdout`, `stderr`, soft-import `otel`, or custom callable exporters)
- **Fail-open** (probe errors never block or mask host LLM calls or original exceptions)
- **Supported clients & APIs**:
  - `openai.OpenAI` and `openai.AsyncOpenAI`:
    - `client.chat.completions.create` (sync/async, non-streaming and streaming)
    - `client.responses.create` (sync/async, non-streaming and streaming)
    - OpenAI-compatible providers via `base_url` (Mistral, DeepSeek, xAI, Google Gemini, OpenRouter, Groq, Together, Fireworks, Perplexity) with automatic `provider` inference from `base_url`
  - `anthropic.Anthropic` and `anthropic.AsyncAnthropic`:
    - `client.messages.create` (sync/async, non-streaming and streaming)
    - `client.messages.stream` (sync/async context manager)
    - Normalizes prompt cache tokens into `tokens_in = input_tokens + cache_read_input_tokens + cache_creation_input_tokens`, preserving `tokens_cached` and `tokens_cache_write`
  - `google.genai.Client`:
    - `client.models.generate_content` and `client.models.generate_content_stream` (sync)
    - `client.aio.models.generate_content` and `client.aio.models.generate_content_stream` (async, including `async with client.aio`)
    - Normalizes `thoughts_token_count` into `tokens_out`, `tool_use_prompt_token_count` into `tokens_in`, and preserves `cached_content_token_count` as `tokens_cached`
  - `mistralai.Mistral`:
    - `client.chat.complete` and `client.chat.stream` (sync)
    - `client.chat.complete_async` and `client.chat.stream_async` (async)
    - Unwraps `CompletionEvent.data` chunks and extracts prompt/completion/cached tokens
  - `ashline.record(...)`: manual fail-open metadata helper for any other native or custom LLM SDK (e.g., internal gateways)

Events strictly conform to [`schema/event.v1.json`](https://github.com/jacqueskang/ashline/blob/main/schema/event.v1.json).

## 3-Step Quickstart

### OpenAI (`chat.completions` / `responses`)

```python
from openai import OpenAI
import ashline

# 1. Wrap your official client (OpenAI / AsyncOpenAI, including custom base_url)
client = ashline.wrap(OpenAI(), app_id="support-bot")

# 2. Scope attribution metadata via contextvars (use `async with` for AsyncOpenAI)
with ashline.context(feature="refund-reply", session_id="sess_123"):
    resp = client.chat.completions.create(
        model="gpt-4.1-mini",
        messages=[{"role": "user", "content": "Hello"}],
    )

    resp2 = client.responses.create(
        model="gpt-4.1-mini",
        input="Summarize the refund policy.",
    )

# 3. Analyze locally with the Ashline CLI
# $ ashline analyze
```

### Anthropic (`messages.create` / `messages.stream`)

```python
import anthropic
import ashline

client = ashline.wrap(anthropic.Anthropic(), app_id="support-bot")

with ashline.context(feature="doc-summary", session_id="sess_456"):
    msg = client.messages.create(
        model="claude-sonnet-4-5",
        max_tokens=512,
        messages=[{"role": "user", "content": "Summarize this doc."}],
    )

    with client.messages.stream(
        model="claude-sonnet-4-5",
        max_tokens=512,
        messages=[{"role": "user", "content": "Outline key risks."}],
    ) as stream:
        for text in stream.text_stream:
            pass
```

### Google Gemini (`google-genai`)

```python
from google import genai
import ashline

client = ashline.wrap(genai.Client(), app_id="support-bot")

with ashline.context(feature="gemini-summary", session_id="sess_456"):
    resp = client.models.generate_content(
        model="gemini-2.5-flash",
        contents="Summarize this policy.",
    )
    for chunk in client.models.generate_content_stream(
        model="gemini-2.5-flash",
        contents="List key risks.",
    ):
        pass
```

### Mistral AI (`mistralai`)

```python
from mistralai import Mistral
import ashline

client = ashline.wrap(Mistral(api_key="..."), app_id="support-bot")

with ashline.context(feature="fast-triage", session_id="sess_789"):
    resp = client.chat.complete(
        model="mistral-5-nano",
        messages=[{"role": "user", "content": "Classify this ticket."}],
    )
    for event in client.chat.stream(
        model="mistral-5-nano",
        messages=[{"role": "user", "content": "Explain briefly."}],
    ):
        pass
```

### OpenAI-Compatible Providers (DeepSeek, xAI, OpenRouter, etc.)

`ashline.wrap()` automatically detects the normalized `provider` from `base_url` for known OpenAI-compatible endpoints (you can still pass `provider="..."` to override):

```python
from openai import OpenAI
import ashline

client = ashline.wrap(
    OpenAI(api_key="...", base_url="https://api.mistral.ai/v1"),
    app_id="support-bot",
)

with ashline.context(feature="fast-triage"):
    resp = client.chat.completions.create(
        model="mistral-5-nano",
        messages=[{"role": "user", "content": "Classify this ticket."}],
    )
```

### Frameworks & Multi-Client Apps (`ashline.instrument`)

When an orchestration framework (LangChain, Microsoft Agent Framework, LlamaIndex) instantiates official SDK clients internally, or your app creates clients across many modules, opt in explicitly at startup:

```python
import ashline

# Explicit, idempotent, and reversible (never patches httpx/urllib3)
ashline.instrument("openai", "anthropic", app_id="support-agent", env="prod")

with ashline.context(feature="refund-reply", session_id="sess_123"):
    ...  # any LangChain / MAF / native SDK call inside this scope is attributed

# Restore original SDK methods (e.g. in test teardown)
ashline.uninstrument()
```

`ashline.instrument()` is reentrancy-safe alongside `ashline.wrap(client)` and never mutates request kwargs. For copy-paste LangChain and Microsoft Agent Framework (MAF) recipes, see [`docs/framework-recipes.md`](https://github.com/jacqueskang/ashline/blob/main/docs/framework-recipes.md).

### Any Native or Custom SDK (`ashline.record`)

```python
import ashline

with ashline.context(feature="doc-qa", session_id="sess_789"):
    # After calling mistralai or any custom client:
    ashline.record(
        provider="mistral",
        model="mistral-5-nano",
        tokens_in=500,
        tokens_out=120,
        tokens_cached=200,
        latency_ms=310,
    )
```

## Analyze Locally with the Ashline CLI

The Python SDK captures metadata only; install the standalone Go CLI to attribute spend, surface deterministic Tier 1 / Tier 2 savings rules, and export FOCUS 1.5 CSV locally (interactive demo: [jacqueskang.github.io/ashline](https://jacqueskang.github.io/ashline/)):

```bash
# Install the Go CLI binary (Linux / macOS, SHA-256 verified)
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/scripts/install.sh | sh

# Analyze your local .ashline/ event logs
ashline analyze
```

```text
FEATURE           CALLS    TOKENS (IN/OUT)   CACHED   EST. COST    SHARE
------------------------------------------------------------------------
contract-review     136   15.83M / 840.40K      63%     $172.60    66.6%
doc-summary         105   18.37M / 887.69K      66%      $36.66    14.1%
refund-triage       126    11.09M / 13.93K       1%      $27.72    10.7%
------------------------------------------------------------------------
  [Tier 1] Consider Batch API for refund-triage / gpt-4o-2024-08-06 (est. save $13.86 / 50.0%)
  [Tier 1] Enable prompt caching for refund-triage / gpt-4o-2024-08-06 (est. save $6.79 / 24.5%)
  [Tier 2] Candidate: downgrade gpt-4o-2024-08-06 → gpt-4o-mini (verify quality first) (est. save $26.06 / 94.0%)
```

### Configuration (Optional Environment Variables)

Precedence (highest to lowest): `context(...)` > `wrap(...)` > `instrument(...)` > environment variables > defaults.

| Variable | Default | Description |
| --- | --- | --- |
| `ASHLINE_APP_ID` | `default` | Default `app_id` tag |
| `ASHLINE_ENV` | *(unset)* | Optional `env` tag (omitted if unset) |
| `ASHLINE_EXPORTER` | `file` | `file` (JSONL append), `stdout`, `stderr`, or `otel` (soft-imports host `opentelemetry-api`). You can also pass a callable `(event_dict) -> None` (or object with `.emit(event)`) directly via `exporter=...`. |
| `ASHLINE_LOG_PATH` | `.ashline/events-YYYY-MM-DD.jsonl` | Output file or directory path when `exporter="file"` (explicit file paths stay single-file unless `ASHLINE_ROTATE=daily`) |
| `ASHLINE_ROTATE` | `daily` (default/dir) | `daily` (UTC daily rotation `events-YYYY-MM-DD.jsonl`) or `none` (single `events.jsonl`) |
| `ASHLINE_RETENTION_DAYS` | *(unset)* | Opt-in positive integer (e.g. `30`) to prune expired daily files once per UTC day; never deletes undated `events.jsonl` |

> **Production marker & recipes:** Emitted JSONL events include `"ashline":"event.v1"` for unambiguous log routing (optional in `schema/event.v1.json`). For K8s Fluent Bit, AWS Lambda Firehose, GCP Cloud Run, and OTel Collector setups, see [`docs/production-recipes.md`](https://github.com/jacqueskang/ashline/blob/main/docs/production-recipes.md).
>
> **OpenTelemetry note:** `pip install "ashline[otel]"` installs only `opentelemetry-api>=1.20`. Ashline never creates a `TracerProvider` or background threads; avoid head-based sampling on `scope.name == "ashline"` spans if you need exact cost totals.
>
> **Streaming note:** Ashline never mutates request parameters (such as `stream_options`). If a streamed response ends without `usage` data, the event is skipped (and logged at `DEBUG` level) rather than fabricating `0` tokens.

## Running Static Analysis & Unit Tests

From the repository root (install dev tools via `pip install jsonschema ruff mypy`):

```bash
ruff check --config sdks/python/pyproject.toml sdks/python scripts/validate_schema.py
ruff format --check --config sdks/python/pyproject.toml sdks/python scripts/validate_schema.py
mypy --config-file sdks/python/pyproject.toml sdks/python/src
PYTHONPATH=sdks/python/src python3 -m unittest discover -s sdks/python/tests -v
```
