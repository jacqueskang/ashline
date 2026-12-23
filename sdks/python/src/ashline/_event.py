"""Whitelist-only event builder aligned with schema/event.v1.json."""

from __future__ import annotations

import asyncio
import os
import re
import sys
import uuid
from collections.abc import Mapping
from datetime import datetime, timezone
from typing import Any, TypeGuard

SCHEMA_VERSION = "1"
SDK_VERSION = "0.1.3"
SDK_NAME = f"ashline-python/{SDK_VERSION}"
DEFAULT_APP_ID = "default"
DEFAULT_PROVIDER = "openai"

_PROVIDER_RE = re.compile(r"^[a-z0-9][a-z0-9._-]*$")


def _is_nonneg_int(value: Any) -> TypeGuard[int]:
    return isinstance(value, int) and not isinstance(value, bool) and value >= 0


def _clean_str(value: Any, max_len: int) -> str | None:
    if isinstance(value, str) and value:
        return value[:max_len]
    return None


def normalize_provider(value: str | None) -> str:
    """Return a schema-compliant normalized provider identifier."""
    if isinstance(value, str):
        candidate = value.strip().lower()[:64]
        if candidate and _PROVIDER_RE.match(candidate):
            return candidate
    return DEFAULT_PROVIDER


def utc_now_rfc3339() -> str:
    """Return the current UTC timestamp formatted as RFC 3339 with trailing Z."""
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def extract_usage(obj: Any) -> tuple[int, int, int | None] | None:
    """Extract (tokens_in, tokens_out, tokens_cached) via strict attribute whitelist."""
    if obj is None:
        return None
    usage = getattr(obj, "usage", None)
    if usage is None:
        return None

    prompt_tokens = getattr(usage, "prompt_tokens", None)
    completion_tokens = getattr(usage, "completion_tokens", None)
    if not _is_nonneg_int(prompt_tokens) or not _is_nonneg_int(completion_tokens):
        return None

    tokens_cached: int | None = None
    prompt_details = getattr(usage, "prompt_tokens_details", None)
    if prompt_details is not None:
        cached = getattr(prompt_details, "cached_tokens", None)
        if _is_nonneg_int(cached):
            tokens_cached = cached

    return prompt_tokens, completion_tokens, tokens_cached


def extract_responses_usage(obj: Any) -> tuple[int, int, int | None] | None:
    """Extract (tokens_in, tokens_out, tokens_cached) from an OpenAI Responses object."""
    if obj is None:
        return None
    usage = getattr(obj, "usage", None)
    if usage is None:
        return None

    input_tokens = getattr(usage, "input_tokens", None)
    output_tokens = getattr(usage, "output_tokens", None)
    if not _is_nonneg_int(input_tokens) or not _is_nonneg_int(output_tokens):
        return None

    tokens_cached: int | None = None
    input_details = getattr(usage, "input_tokens_details", None)
    if input_details is not None:
        cached = getattr(input_details, "cached_tokens", None)
        if _is_nonneg_int(cached):
            tokens_cached = cached

    return input_tokens, output_tokens, tokens_cached


def extract_anthropic_usage_fields(
    usage: Any,
) -> tuple[int | None, int | None, int | None, int | None]:
    """Extract raw (input_tokens, output_tokens, cache_read, cache_write) from usage."""
    if usage is None:
        return None, None, None, None

    raw_in = getattr(usage, "input_tokens", None)
    raw_out = getattr(usage, "output_tokens", None)
    raw_cache_read = getattr(usage, "cache_read_input_tokens", None)
    raw_cache_write = getattr(usage, "cache_creation_input_tokens", None)

    uncached_in = raw_in if _is_nonneg_int(raw_in) else None
    tokens_out = raw_out if _is_nonneg_int(raw_out) else None
    cache_read = raw_cache_read if _is_nonneg_int(raw_cache_read) else None
    cache_write = raw_cache_write if _is_nonneg_int(raw_cache_write) else None
    return uncached_in, tokens_out, cache_read, cache_write


def normalize_anthropic_usage(
    uncached_in: int | None,
    output_tokens: int | None,
    cache_read: int | None,
    cache_write: int | None,
) -> tuple[int, int, int | None, int | None] | None:
    """Normalize Anthropic usage into schema (tokens_in, tokens_out, cached, cache_write).

    In ``schema/event.v1.json``, ``tokens_in`` represents total input tokens
    (uncached + cache read + cache write).
    """
    if uncached_in is None or output_tokens is None:
        return None
    tokens_in = uncached_in + (cache_read or 0) + (cache_write or 0)
    return tokens_in, output_tokens, cache_read, cache_write


def extract_anthropic_usage(obj: Any) -> tuple[int, int, int | None, int | None] | None:
    """Extract and normalize Anthropic usage from a Message object."""
    if obj is None:
        return None
    usage = getattr(obj, "usage", None)
    if usage is None:
        return None
    uncached_in, tokens_out, cache_read, cache_write = extract_anthropic_usage_fields(usage)
    return normalize_anthropic_usage(uncached_in, tokens_out, cache_read, cache_write)


def extract_google_genai_usage(obj: Any) -> tuple[int, int, int | None] | None:
    """Extract (tokens_in, tokens_out, tokens_cached) from a google-genai response/chunk.

    Uses a strict attribute whitelist on ``usage_metadata`` without touching
    prompt or candidate payloads. Thinking tokens (``thoughts_token_count``)
    are included in ``tokens_out`` because Gemini bills them at the output rate.
    """
    if obj is None:
        return None
    usage = getattr(obj, "usage_metadata", None)
    if usage is None:
        return None

    prompt_tokens = getattr(usage, "prompt_token_count", None)
    if not _is_nonneg_int(prompt_tokens):
        return None
    tool_prompt = getattr(usage, "tool_use_prompt_token_count", None)
    tokens_in = prompt_tokens + (tool_prompt if _is_nonneg_int(tool_prompt) else 0)

    cand_tokens = getattr(usage, "candidates_token_count", None)
    thought_tokens = getattr(usage, "thoughts_token_count", None)
    if not _is_nonneg_int(cand_tokens) and not _is_nonneg_int(thought_tokens):
        return None
    tokens_out = (cand_tokens if _is_nonneg_int(cand_tokens) else 0) + (
        thought_tokens if _is_nonneg_int(thought_tokens) else 0
    )

    cached = getattr(usage, "cached_content_token_count", None)
    tokens_cached = cached if _is_nonneg_int(cached) else None
    return tokens_in, tokens_out, tokens_cached


def extract_google_genai_model(obj: Any) -> str | None:
    """Extract model identifier from a google-genai response/chunk via whitelist."""
    if obj is None:
        return None
    return _clean_str(getattr(obj, "model_version", None), 128) or _clean_str(
        getattr(obj, "model", None), 128
    )


def extract_model(obj: Any) -> str | None:
    """Extract response/chunk model name via strict attribute whitelist."""
    if obj is None:
        return None
    return _clean_str(getattr(obj, "model", None), 128)


def extract_status_code(exc: BaseException) -> int | None:
    """Extract HTTP status code (0..599) from an exception without reading bodies/headers."""
    code = getattr(exc, "status_code", None)
    if _is_nonneg_int(code) and code <= 599:
        return code

    response = getattr(exc, "response", None)
    if response is not None:
        resp_code = getattr(response, "status_code", None)
        if _is_nonneg_int(resp_code) and resp_code <= 599:
            return resp_code

    err_code = getattr(exc, "code", None)
    if _is_nonneg_int(err_code) and err_code <= 599:
        return err_code

    return None


def classify_exception(exc: BaseException) -> str:
    """Map an exception to schema outcome_status: cancelled | timeout | error."""
    if isinstance(exc, asyncio.CancelledError):
        return "cancelled"
    if isinstance(exc, (TimeoutError, asyncio.TimeoutError)):
        return "timeout"
    for mod_name in ("openai", "anthropic"):
        mod = sys.modules.get(mod_name)
        if mod is not None:
            timeout_cls = getattr(mod, "APITimeoutError", None)
            if isinstance(timeout_cls, type) and isinstance(exc, timeout_cls):
                return "timeout"
    return "error"


def build_event(
    *,
    ctx: Mapping[str, str],
    wrap_app_id: str | None,
    wrap_env: str | None,
    wrap_team: str | None,
    provider: str,
    model: str | None,
    tokens_in: int,
    tokens_out: int,
    tokens_cached: int | None = None,
    tokens_cache_write: int | None = None,
    latency_ms: int | None = None,
    status_code: int | None = None,
    retry_count: int | None = None,
    is_stream: bool | None = None,
    outcome_status: str | None = None,
) -> dict[str, Any]:
    """Construct a schema-compliant event dictionary containing metadata only."""
    env_app_id = os.environ.get("ASHLINE_APP_ID")
    app_id = (
        _clean_str(ctx.get("app_id"), 128)
        or _clean_str(wrap_app_id, 128)
        or _clean_str(env_app_id, 128)
        or DEFAULT_APP_ID
    )

    event: dict[str, Any] = {
        "schema_version": SCHEMA_VERSION,
        "event_id": str(uuid.uuid4()),
        "ts": utc_now_rfc3339(),
        "app_id": app_id,
        "provider": normalize_provider(provider),
        "model": _clean_str(model, 128) or "unknown",
        "tokens_in": tokens_in if _is_nonneg_int(tokens_in) else 0,
        "tokens_out": tokens_out if _is_nonneg_int(tokens_out) else 0,
    }

    if _is_nonneg_int(tokens_cached):
        event["tokens_cached"] = tokens_cached
    if _is_nonneg_int(tokens_cache_write):
        event["tokens_cache_write"] = tokens_cache_write

    feature = _clean_str(ctx.get("feature"), 128)
    if feature is not None:
        event["feature"] = feature

    team = _clean_str(ctx.get("team"), 128) or _clean_str(wrap_team, 128)
    if team is not None:
        event["team"] = team

    env_val = (
        _clean_str(ctx.get("env"), 64)
        or _clean_str(wrap_env, 64)
        or _clean_str(os.environ.get("ASHLINE_ENV"), 64)
    )
    if env_val is not None:
        event["env"] = env_val

    session_id = _clean_str(ctx.get("session_id"), 128)
    if session_id is not None:
        event["session_id"] = session_id

    if _is_nonneg_int(latency_ms):
        event["latency_ms"] = latency_ms
    if _is_nonneg_int(status_code) and status_code <= 599:
        event["status_code"] = status_code
    if _is_nonneg_int(retry_count):
        event["retry_count"] = retry_count
    if isinstance(is_stream, bool):
        event["is_stream"] = is_stream
    if outcome_status in ("success", "error", "timeout", "cancelled"):
        event["outcome_status"] = outcome_status

    event["sdk"] = SDK_NAME
    return event
