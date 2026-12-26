"""Optional soft-import OpenTelemetry exporter for Ashline (zero mandatory deps)."""

from __future__ import annotations

import logging
import time
from datetime import datetime, timezone
from typing import Any

from ._event import EVENT_MARKER, SDK_VERSION

OTLP_SCOPE_NAME = "ashline"
OTLP_MARKER_ATTR = "ashline.marker"
OTLP_SPAN_NAME = "ashline.llm.call"

logger = logging.getLogger("ashline")


def event_to_otel_attributes(event: dict[str, Any]) -> dict[str, str | int | bool]:
    """Map a validated metadata-only Ashline event to the M2 CLI OTLP whitelist."""
    attrs: dict[str, str | int | bool] = {
        OTLP_MARKER_ATTR: EVENT_MARKER,
        "ashline.event_id": str(event["event_id"]),
        "ashline.app_id": str(event["app_id"]),
        "gen_ai.provider.name": str(event["provider"]),
        "gen_ai.response.model": str(event["model"]),
        "gen_ai.usage.input_tokens": int(event["tokens_in"]),
        "gen_ai.usage.output_tokens": int(event["tokens_out"]),
    }

    int_mappings = (
        ("tokens_cached", "gen_ai.usage.cache_read.input_tokens"),
        ("tokens_cache_write", "gen_ai.usage.cache_creation.input_tokens"),
        ("tokens_reasoning", "gen_ai.usage.reasoning_tokens"),
        ("latency_ms", "ashline.latency_ms"),
        ("status_code", "ashline.status_code"),
        ("retry_count", "ashline.retry_count"),
    )
    for src, dst in int_mappings:
        val = event.get(src)
        if isinstance(val, int) and not isinstance(val, bool):
            attrs[dst] = val

    str_mappings = (
        ("reasoning_effort", "gen_ai.request.reasoning_effort"),
        ("feature", "ashline.feature"),
        ("team", "ashline.team"),
        ("env", "ashline.env"),
        ("session_id", "ashline.session_id"),
        ("outcome_status", "ashline.outcome_status"),
        ("sdk", "ashline.sdk"),
    )
    for src, dst in str_mappings:
        val = event.get(src)
        if isinstance(val, str) and val:
            attrs[dst] = val

    for bool_src, bool_dst in (
        ("uses_tools", "ashline.uses_tools"),
        ("uses_structured_output", "ashline.uses_structured_output"),
        ("is_stream", "ashline.is_stream"),
    ):
        bool_val = event.get(bool_src)
        if isinstance(bool_val, bool):
            attrs[bool_dst] = bool_val

    return attrs


def event_timestamps_ns(event: dict[str, Any]) -> tuple[int, int]:
    """Compute (start_time_ns, end_time_ns) from event['ts'] and optional latency_ms."""
    raw_ts = event.get("ts")
    end_ns = time.time_ns()
    if isinstance(raw_ts, str) and raw_ts:
        try:
            iso = raw_ts[:-1] + "+00:00" if raw_ts.endswith("Z") else raw_ts
            dt = datetime.fromisoformat(iso)
            if dt.tzinfo is None:
                dt = dt.replace(tzinfo=timezone.utc)
            end_ns = int(dt.timestamp() * 1_000_000_000)
        except ValueError:
            pass

    latency = event.get("latency_ms")
    if isinstance(latency, int) and not isinstance(latency, bool) and latency >= 0:
        start_ns = max(0, end_ns - latency * 1_000_000)
    else:
        start_ns = end_ns
    return start_ns, end_ns


def emit_otel_span(trace_mod: Any, event: dict[str, Any]) -> None:
    """Emit a flat zero-payload Span using the host's registered TracerProvider."""
    tracer = trace_mod.get_tracer(OTLP_SCOPE_NAME, SDK_VERSION)
    attrs = event_to_otel_attributes(event)
    start_ns, end_ns = event_timestamps_ns(event)
    span = tracer.start_span(OTLP_SPAN_NAME, start_time=start_ns, attributes=attrs)
    span.end(end_time=end_ns)


def load_otel_trace_module() -> Any | None:
    """Soft-import ``opentelemetry.trace`` without creating providers or threads."""
    try:
        from opentelemetry import trace  # type: ignore[import-not-found]
    except ImportError:
        logger.warning(
            "ashline: exporter='otel' requires 'opentelemetry-api' installed in host app; "
            "disabling export"
        )
        return None
    return trace
