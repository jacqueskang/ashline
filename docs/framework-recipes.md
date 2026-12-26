# Framework & Multi-Client Integration Recipes

Ashline keeps its Python SDK at **zero mandatory runtime dependencies** (`dependencies = []`), **zero payload capture**, and **fail-open** semantics. Instead of shipping heavy framework-specific plugins, pick the lightest entry point that matches your stack:

| Scenario | Recommended API | Why |
| --- | --- | --- |
| Direct official SDK / no monkey-patching / per-instance config | `ashline.wrap(client)` | Local, explicit, zero global state, isolated tests |
| LangChain, Microsoft Agent Framework (MAF), LlamaIndex, multi-module apps | `ashline.instrument(...)` | One line covers every call through installed official SDK resource classes; idempotent, reversible, reentrancy-safe |
| Framework callbacks / middleware / raw `httpx` / custom gateways | `ashline.record(...)` | Thin, strictly zero-payload writer conforming to `schema/event.v1.json` |
| Existing OpenTelemetry `gen_ai.*` pipeline | Go CLI OTel-in (future opt-in) | Zero new SDK required once third-party `gen_ai.*` decoding is enabled |

> **No hidden magic:** `ashline.instrument()` only runs when you call it explicitly. Ashline never installs `sitecustomize` hooks, never patches `httpx`/`urllib3` transport layers, and never mutates request arguments (such as injecting `stream_options`).

---

## 1. LangChain

### Option A (Recommended): `ashline.instrument(...)`

```python
import ashline
from langchain_openai import ChatOpenAI
from langchain_anthropic import ChatAnthropic

# Call once at app startup (explicit, idempotent, reversible via ashline.uninstrument())
ashline.instrument("openai", "anthropic", app_id="support-agent", env="prod")

llm = ChatOpenAI(
    model="gpt-4.1-mini",
    # Required for OpenAI streaming so the final chunk carries usage metadata.
    stream_usage=True,
)
claude = ChatAnthropic(model="claude-sonnet-4-5")

with ashline.context(feature="refund-reply", session_id="sess_123"):
    resp = llm.invoke("Draft a concise refund confirmation.")
    resp2 = claude.invoke("Check policy compliance.")
```

- Uses official SDK resource classes under the hood (`Completions.create`, `Responses.create`/`stream`, `Messages.create`/`stream`).
- Works seamlessly with LangGraph and async chains (`async with ashline.context(...)`).
- Streaming without `usage` is skipped rather than fabricating `0` tokens.

### Option B (Fallback): Zero-Payload `BaseCallbackHandler`

If your environment disallows class-method instrumentation or uses a custom LangChain chat model, drop in this ~30-line callback handler. It reads **only** `usage_metadata` and model identifiers—never message text.

```python
from typing import Any
from langchain_core.callbacks import BaseCallbackHandler
from langchain_core.outputs import LLMResult
import ashline


class AshlineCallbackHandler(BaseCallbackHandler):
    def __init__(self, *, provider: str = "openai", app_id: str | None = None) -> None:
        self._provider = provider
        self._app_id = app_id

    def on_llm_end(self, response: LLMResult, **kwargs: Any) -> None:
        for gen_list in response.generations:
            for gen in gen_list:
                msg = getattr(gen, "message", None)
                usage = getattr(msg, "usage_metadata", None) if msg is not None else None
                if not isinstance(usage, dict):
                    continue
                meta = getattr(msg, "response_metadata", {}) or {}
                model = meta.get("model_name") or meta.get("model") or "unknown"
                input_details = usage.get("input_token_details") or {}
                ashline.record(
                    provider=self._provider,
                    model=str(model),
                    tokens_in=int(usage.get("input_tokens", 0)),
                    tokens_out=int(usage.get("output_tokens", 0)),
                    tokens_cached=int(input_details.get("cache_read", 0)) or None,
                    tokens_cache_write=int(input_details.get("cache_creation", 0)) or None,
                    app_id=self._app_id,
                )


llm = ChatOpenAI(model="gpt-4.1-mini", callbacks=[AshlineCallbackHandler(provider="openai")])
```

---

## 2. Microsoft Agent Framework (MAF)

### Option A: `ashline.instrument("openai")`

When MAF runs against OpenAI or Azure OpenAI via the official `openai` SDK:

```python
import ashline

ashline.instrument("openai", app_id="maf-service", env="prod")

with ashline.context(feature="triage-agent", session_id="thread_42"):
    result = await agent.run("Route this customer ticket.")
```

OpenAI-compatible `base_url` endpoints (DeepSeek, xAI, Mistral, OpenRouter, Google Gemini) are inferred automatically from the underlying client.

### Option B: Lightweight `ChatMiddleware` (`ashline.record`)

To attribute each agent automatically using MAF's middleware hook without touching SDK classes:

```python
import time
import ashline


async def ashline_chat_middleware(context, next_fn) -> None:
    start_ns = time.monotonic_ns()
    await next_fn(context)
    result = getattr(context, "result", None)
    usage = getattr(result, "usage_details", None)
    if usage is None:
        return
    tokens_in = getattr(usage, "input_token_count", None)
    tokens_out = getattr(usage, "output_token_count", None)
    if tokens_in is None or tokens_out is None:
        return
    latency_ms = max(0, (time.monotonic_ns() - start_ns) // 1_000_000)
    ashline.record(
        provider="openai",
        model=str(getattr(result, "model_id", None) or "unknown"),
        tokens_in=int(tokens_in),
        tokens_out=int(tokens_out),
        latency_ms=latency_ms,
        feature=getattr(getattr(context, "agent", None), "name", None),
    )
```

---

## 3. Raw `httpx` / Internal Gateways (`ashline.record`)

For non-SDK HTTP calls, record only numeric token metadata and attribution tags. `ashline.record(...)` rejects any unknown or payload keyword arguments (`prompt`, `messages`, `content`, `response`) with `TypeError`.

```python
import ashline

with ashline.context(feature="internal-rag", session_id="sess_99"):
    # After receiving your HTTP response JSON:
    usage = payload.get("usage", {})
    ashline.record(
        provider="openai",
        model=payload.get("model", "unknown"),
        tokens_in=int(usage["prompt_tokens"]),
        tokens_out=int(usage["completion_tokens"]),
        latency_ms=elapsed_ms,
    )
```

---

## Coexistence, Precedence & Cleanup

- **Safe coexistence with `wrap(client)`:** An internal `ContextVar` reentrancy guard (`_in_flight`) guarantees that if `ashline.instrument()` and `ashline.wrap(client)` are both active—or if an SDK helper internally calls a lower-level `.create()`—only the outermost layer emits **1 event**.
- **Field precedence (highest → lowest):**
  1. `ashline.context(...)`
  2. `ashline.wrap(client, ...)`
  3. `ashline.instrument(..., ...)`
  4. Environment variables (`ASHLINE_APP_ID`, `ASHLINE_ENV`)
  5. Defaults (`app_id="default"`)
- **Clean teardown (e.g., tests):** Call `ashline.uninstrument()` (or `ashline.uninstrument("openai")`) to restore the exact original class methods.
