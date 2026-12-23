# Ashline

**Local-first AI cost attribution and optimization — see which feature spent what, and which model or strategy saves money.**

**Zero payload** · **Zero proxy** · **Local-first** · **Apache-2.0**

```text
Ashline Cost Attribution  |  2026-12-23 09:01Z .. 2026-12-23 10:59Z
Source: examples/demo.jsonl  |  Grouped by: feature  |  Currency: USD
Intel: 2026-12-23.2 (embedded)

FEATURE          CALLS   TOKENS (IN/OUT)   CACHED   EST. COST    SHARE
----------------------------------------------------------------------
doc-summary          8    71.80K / 4.88K      64%       $0.18    48.8%
refund-triage       14    54.50K / 1.33K       4%       $0.15    40.6%
(unattributed)       2       7.90K / 800       0%       $0.03     8.8%
rag-search           6    19.80K / 1.33K      59%     $0.0065     1.8%
----------------------------------------------------------------------
TOTAL               30   154.00K / 8.34K      39%       $0.36   100.0%

Summary
  Calls: 30 (errors: 2, timeouts: 1)  |  Unattributed: 8.8% ($0.03)

Recommendations
  [Tier 1] Enable prompt caching for refund-triage / gpt-4o (est. save $0.03 / 21.3%)
           14 calls averaging 3893 input tokens with only 4.2% cache hit rate. Assuming 50% of prompt prefix is cacheable (conservative estimate), caching saves ~$0.03.
  [Tier 1] Switch gpt-4o → gpt-4.1 (lossless upgrade) (est. save $0.03 / 20.8%)
           14 calls on gpt-4o cost $0.15 vs $0.12 on gpt-4.1, saving $0.03 (20.8%) with same-provider upgrade parity.
  [Tier 1] Switch gpt-4o → gpt-4.1 (lossless upgrade) (est. save $0.0027 / 20.0%)
           1 calls on gpt-4o cost $0.01 vs $0.01 on gpt-4.1, saving $0.0027 (20.0%) with same-provider upgrade parity.
  [Tier 1] Investigate failures & retries on refund-triage / gpt-4o
           2 errors, 1 timeouts (21.4% failure rate), and 5 total retries across 14 calls; fixing transient errors eliminates wasted spend with zero quality risk.
  [Tier 2] Candidate: downgrade gpt-4o → gpt-4o-mini (verify quality first) (est. save $0.14 / 94.0%)
           14 calls averaging 95 output tokens on gpt-4o ($0.15). Switching to gpt-4o-mini ($0.0088) could save $0.14 (94.0%); run a quality evaluation on your own samples before switching.
```

> **Status:** Phase 1 (`v0.1.0`). No account, no API key, no outbound telemetry, and no prompts/responses leave your machine.

## Try It in 5 Seconds (No API Key Required)

Build the Go CLI (or download a pre-built binary from [GitHub Releases](https://github.com/jacqueskang/ashline/releases)) and run it against the bundled zero-payload demo log:

```bash
# Build from source (Go 1.26+, zero external Go dependencies)
go build -C cli -o ../ashline ./cmd/ashline

# Feature-level spend attribution + deterministic Tier 1 / Tier 2 suggestions
./ashline analyze examples/demo.jsonl --offline

# Export FinOps FOCUS 1.5 daily-rollup CSV
./ashline analyze examples/demo.jsonl --offline --format focus
```

## Add to Your App in 3 Steps

Install the Python thin SDK (Python `>= 3.10`, **zero mandatory runtime dependencies**):

```bash
pip install ashline
```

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

# 3. Analyze local JSONL metadata (default: .ashline/events.jsonl)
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

See [`sdks/python/README.md`](sdks/python/README.md) and [`cli/README.md`](cli/README.md) for all flags, environment variables, and streaming/caching notes.

## `v0.1.0` Support Scope

**Included in `v0.1.0`:**

- **Python SDK (`ashline`)**:
  - `openai.OpenAI` / `openai.AsyncOpenAI`: `chat.completions.create` and `responses.create` (sync/async, streaming & non-streaming, custom `base_url` gateways)
  - `anthropic.Anthropic` / `anthropic.AsyncAnthropic`: `messages.create` (sync/async, streaming & non-streaming) and `messages.stream` (sync/async context managers) with prompt cache read/write normalization
  - `ashline.context(...)` (`contextvars`) attribution scopes and local `file` / `stdout` exporters
- **Go Core CLI (`ashline`)**:
  - Zero-daemon local analyzer (`--by feature|model|feature,model`, `--format table|json|focus`)
  - Accurate prompt cache read + write (`tokens_cache_write`) cost calculation
  - Pull-only model intelligence pack (24h TTL, ETag), `--intel <file>`, `--offline`, `--refresh-intel`, and embedded fallback snapshot (`18` OpenAI & Anthropic models)
  - Deterministic, zero-token Tier 1 and Tier 2 optimization recommendations
- **Contracts & Demo**:
  - `schema/event.v1.json`, `schema/intel.v1.json` (JSON Schema Draft 2020-12), `intel/models.v1.json`, and `examples/demo.jsonl`

**Roadmap & Feedback:**

Need a TypeScript/Node SDK, additional providers, or real-bill reconciliation? Open an issue in [GitHub Issues](https://github.com/jacqueskang/ashline/issues) to help prioritize what ships next.

## Core Principles

- **Zero payload:** Strictly excludes prompts, responses, headers, and API keys.
- **Zero proxy:** LLM calls go directly to your provider; no online proxy sits in the critical path.
- **Local-first:** No account or outbound telemetry required by default.

## Repository Layout

| Path | Description |
| --- | --- |
| [`schema/`](schema/) | Unified metadata contracts (`event.v1.json`, `intel.v1.json`) and valid/invalid JSONL fixtures |
| [`intel/`](intel/) | Versioned pull-only model intelligence snapshots (`models.v1.json`) |
| [`examples/`](examples/) | Zero-payload sample event logs (`demo.jsonl`) for instant local tryouts |
| [`cli/`](cli/) | Go core CLI — local analyzer, pull-only intel cache, deterministic Tier 1/2 rules, FOCUS 1.5 CSV export |
| [`sdks/python/`](sdks/python/) | Python thin SDK — context-scoped LLM call metadata probe |
| [`scripts/`](scripts/) | Lightweight repository verification scripts |
| [`.github/`](.github/) | GitHub Actions CI and release workflows |

## Documentation & Verify Locally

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
