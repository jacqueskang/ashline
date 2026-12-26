"""Manual fail-open event recording helper for native or custom LLM SDKs."""

from __future__ import annotations

import logging
import os
from typing import Literal

from ._context import get_current_context
from ._event import build_event
from ._exporter import ExporterArg, build_exporter

logger = logging.getLogger("ashline")


def record(
    *,
    provider: str,
    model: str,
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
    outcome_status: Literal["success", "error", "timeout", "cancelled"] = "success",
    app_id: str | None = None,
    env: str | None = None,
    team: str | None = None,
    feature: str | None = None,
    session_id: str | None = None,
    exporter: ExporterArg = None,
    log_path: str | os.PathLike[str] | None = None,
) -> None:
    """Emit a single metadata-only usage event conforming to ``schema/event.v1.json``.

    Intended for native or custom LLM SDKs not yet wrapped by ``ashline.wrap()``.
    Explicit attribution arguments override enclosing ``ashline.context(...)`` values.
    ``exporter`` accepts ``"file"``, ``"stdout"``, ``"stderr"``, ``"otel"``, or a
    custom callable. Fail-open: internal errors are logged at ``DEBUG`` level
    and never raised.
    """
    try:
        merged_ctx = dict(get_current_context())
        if feature is not None:
            merged_ctx["feature"] = feature
        if team is not None:
            merged_ctx["team"] = team
        if env is not None:
            merged_ctx["env"] = env
        if session_id is not None:
            merged_ctx["session_id"] = session_id
        if app_id is not None:
            merged_ctx["app_id"] = app_id

        event = build_event(
            ctx=merged_ctx,
            wrap_app_id=None,
            wrap_env=None,
            wrap_team=None,
            provider=provider,
            model=model,
            tokens_in=tokens_in,
            tokens_out=tokens_out,
            tokens_cached=tokens_cached,
            tokens_cache_write=tokens_cache_write,
            tokens_reasoning=tokens_reasoning,
            reasoning_effort=reasoning_effort,
            uses_tools=uses_tools,
            uses_structured_output=uses_structured_output,
            latency_ms=latency_ms,
            status_code=status_code,
            retry_count=retry_count,
            is_stream=is_stream,
            outcome_status=outcome_status,
        )
        build_exporter(exporter=exporter, log_path=log_path).emit(event)
    except Exception:
        logger.debug("ashline: failed to record usage event", exc_info=True)
