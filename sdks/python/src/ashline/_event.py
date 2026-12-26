"""Whitelist-only generic event primitives aligned with schema/event.v1.json."""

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
EVENT_MARKER = "event.v1"
SDK_VERSION = "0.3.0"
SDK_NAME = f"ashline-python/{SDK_VERSION}"
DEFAULT_APP_ID = "default"
DEFAULT_PROVIDER = "openai"

_PROVIDER_RE = re.compile(r"^[a-z0-9][a-z0-9._-]*$")


def is_nonneg_int(value: Any) -> TypeGuard[int]:
    """Return True if ``value`` is a non-negative integer (excluding ``bool``)."""
    return isinstance(value, int) and not isinstance(value, bool) and value >= 0


def clean_str(value: Any, max_len: int) -> str | None:
    """Return ``value`` truncated to ``max_len`` if it is a non-empty string."""
    if isinstance(value, str) and value:
        return value[:max_len]
    return None


def extract_reasoning_effort(request: Mapping[str, Any]) -> str | None:
    """Read only the reasoning effort scalar, never traversing arbitrary request payloads."""
    value: Any = request.get("reasoning_effort")
    if value is None:
        reasoning = request.get("reasoning")
        if isinstance(reasoning, Mapping):
            value = reasoning.get("effort")
    if value is None:
        text = request.get("text")
        if isinstance(text, Mapping):
            fmt = text.get("format")
            if isinstance(fmt, Mapping):
                value = fmt.get("reasoning_effort")
    return clean_str(value, 32)


def _cfg_get(cfg: Any, key: str) -> tuple[bool, Any]:
    if isinstance(cfg, Mapping):
        if key in cfg:
            return True, cfg[key]
        return False, None
    if hasattr(cfg, key):
        return True, getattr(cfg, key)
    return False, None


def _is_nonempty_flag(value: Any) -> bool:
    if isinstance(value, (list, tuple, dict, str)):
        return len(value) > 0
    return bool(value)


def request_uses_tools(request: Mapping[str, Any]) -> bool | None:
    """Return tool presence using container truthiness only; never inspect definitions."""
    for key in ("tools", "functions"):
        try:
            if key in request:
                return _is_nonempty_flag(request[key])
        except Exception:
            return None
    config = request.get("config")
    if config is not None:
        try:
            found, value = _cfg_get(config, "tools")
            if found and value is not None:
                return _is_nonempty_flag(value)
        except Exception:
            return None
    return None


def request_uses_structured_output(request: Mapping[str, Any]) -> bool | None:
    """Detect structured-output mode without reading schemas or their contents."""
    for key in ("response_format", "response_schema"):
        try:
            if key not in request:
                continue
            value = request[key]
            if key == "response_format" and isinstance(value, Mapping):
                fmt_type = value.get("type")
                return isinstance(fmt_type, str) and fmt_type not in ("text", "plain_text")
            return bool(value)
        except Exception:
            return None
    text = request.get("text")
    if isinstance(text, Mapping):
        fmt = text.get("format")
        if isinstance(fmt, Mapping):
            fmt_type = fmt.get("type")
            return isinstance(fmt_type, str) and fmt_type not in ("text", "plain_text")
    config = request.get("config")
    if config is not None:
        try:
            found_schema, schema_val = _cfg_get(config, "response_schema")
            if found_schema and schema_val is not None:
                return bool(schema_val)
            found_mime, mime_val = _cfg_get(config, "response_mime_type")
            if found_mime and isinstance(mime_val, str):
                return mime_val.strip().lower() != "text/plain"
        except Exception:
            return None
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


def extract_model(obj: Any) -> str | None:
    """Extract response/chunk model name via strict attribute whitelist."""
    if obj is None:
        return None
    return clean_str(getattr(obj, "model", None), 128)


def extract_status_code(exc: BaseException) -> int | None:
    """Extract HTTP status code (0..599) from an exception without reading bodies/headers."""
    code = getattr(exc, "status_code", None)
    if is_nonneg_int(code) and code <= 599:
        return code

    response = getattr(exc, "response", None)
    if response is not None:
        resp_code = getattr(response, "status_code", None)
        if is_nonneg_int(resp_code) and resp_code <= 599:
            return resp_code

    raw_response = getattr(exc, "raw_response", None)
    if raw_response is not None:
        raw_code = getattr(raw_response, "status_code", None)
        if is_nonneg_int(raw_code) and raw_code <= 599:
            return raw_code

    err_code = getattr(exc, "code", None)
    if is_nonneg_int(err_code) and err_code <= 599:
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
    inst_app_id: str | None = None,
    inst_env: str | None = None,
    inst_team: str | None = None,
    provider: str,
    model: str | None,
    tokens_in: int,
    tokens_out: int,
    tokens_cached: int | None = None,
    tokens_cache_write: int | None = None,
    tokens_reasoning: int | None = None,
    reasoning_effort: str | None = None,
    uses_tools: bool | None = None,
    uses_structured_output: bool | None = None,
    latency_ms: int | None = None,
    status_code: int | None = None,
    retry_count: int | None = None,
    is_stream: bool | None = None,
    outcome_status: str | None = None,
) -> dict[str, Any]:
    """Construct a schema-compliant event dictionary containing metadata only."""
    env_app_id = os.environ.get("ASHLINE_APP_ID")
    app_id = (
        clean_str(ctx.get("app_id"), 128)
        or clean_str(wrap_app_id, 128)
        or clean_str(inst_app_id, 128)
        or clean_str(env_app_id, 128)
        or DEFAULT_APP_ID
    )

    event: dict[str, Any] = {
        "ashline": EVENT_MARKER,
        "schema_version": SCHEMA_VERSION,
        "event_id": str(uuid.uuid4()),
        "ts": utc_now_rfc3339(),
        "app_id": app_id,
        "provider": normalize_provider(provider),
        "model": clean_str(model, 128) or "unknown",
        "tokens_in": tokens_in if is_nonneg_int(tokens_in) else 0,
        "tokens_out": tokens_out if is_nonneg_int(tokens_out) else 0,
    }

    if is_nonneg_int(tokens_cached):
        event["tokens_cached"] = tokens_cached
    if is_nonneg_int(tokens_cache_write):
        event["tokens_cache_write"] = tokens_cache_write
    if is_nonneg_int(tokens_reasoning):
        event["tokens_reasoning"] = tokens_reasoning
    effort = clean_str(reasoning_effort, 32)
    if effort is not None:
        event["reasoning_effort"] = effort
    if isinstance(uses_tools, bool):
        event["uses_tools"] = uses_tools
    if isinstance(uses_structured_output, bool):
        event["uses_structured_output"] = uses_structured_output

    feature = clean_str(ctx.get("feature"), 128)
    if feature is not None:
        event["feature"] = feature

    team = clean_str(ctx.get("team"), 128) or clean_str(wrap_team, 128) or clean_str(inst_team, 128)
    if team is not None:
        event["team"] = team

    env_val = (
        clean_str(ctx.get("env"), 64)
        or clean_str(wrap_env, 64)
        or clean_str(inst_env, 64)
        or clean_str(os.environ.get("ASHLINE_ENV"), 64)
    )
    if env_val is not None:
        event["env"] = env_val

    session_id = clean_str(ctx.get("session_id"), 128)
    if session_id is not None:
        event["session_id"] = session_id

    if is_nonneg_int(latency_ms):
        event["latency_ms"] = latency_ms
    if is_nonneg_int(status_code) and status_code <= 599:
        event["status_code"] = status_code
    if is_nonneg_int(retry_count):
        event["retry_count"] = retry_count
    if isinstance(is_stream, bool):
        event["is_stream"] = is_stream
    if outcome_status in ("success", "error", "timeout", "cancelled"):
        event["outcome_status"] = outcome_status

    event["sdk"] = SDK_NAME
    return event
