# Ashline Python SDK

Thin, metadata-only Python probe for [Ashline](https://github.com/jacqueskang/ashline).

- **Zero mandatory runtime dependencies** (stdlib only; Python `>= 3.10`)
- **Zero payload capture** (never reads, caches, or emits prompts, responses, headers, or API keys)
- **Zero outbound network calls by default** (local `file` JSONL or `stdout` exporter only)
- **Fail-open** (probe errors never block or mask host LLM calls or original exceptions)
- **Supported clients (Phase 1)**: `openai.OpenAI` and `openai.AsyncOpenAI` (`client.chat.completions.create`, sync/async, non-streaming and streaming, including OpenAI-compatible gateways via `base_url`)

Events strictly conform to [`schema/event.v1.json`](../../schema/event.v1.json).

## 3-Step Quickstart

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

# 3. Analyze locally with the Ashline CLI
# $ ashline analyze
```

### Configuration (Optional Environment Variables)

Precedence (highest to lowest): `context(...)` > `wrap(...)` > environment variables > defaults.

| Variable | Default | Description |
| --- | --- | --- |
| `ASHLINE_APP_ID` | `default` | Default `app_id` tag |
| `ASHLINE_ENV` | *(unset)* | Optional `env` tag (omitted if unset) |
| `ASHLINE_EXPORTER` | `file` | `file` (JSONL append) or `stdout` (single-line JSON) |
| `ASHLINE_LOG_PATH` | `.ashline/events.jsonl` | Output file path when `exporter="file"` |

> **Streaming note:** Ashline never mutates request parameters (such as `stream_options`). If a streamed response ends without `usage` data, the event is skipped (and logged at `DEBUG` level) rather than fabricating `0` tokens.

## Running Static Analysis & Unit Tests

From the repository root (install dev tools via `pip install jsonschema ruff mypy`):

```bash
ruff check --config sdks/python/pyproject.toml sdks/python scripts/validate_schema.py
ruff format --check --config sdks/python/pyproject.toml sdks/python scripts/validate_schema.py
mypy --config-file sdks/python/pyproject.toml sdks/python/src
PYTHONPATH=sdks/python/src python3 -m unittest discover -s sdks/python/tests -v
```
