"""Shared fail-open call executors and base proxy helpers for Ashline."""

from __future__ import annotations

import asyncio
import logging
import time
from collections.abc import Callable, Mapping
from contextvars import ContextVar
from dataclasses import dataclass
from types import TracebackType
from typing import Any

from ._context import get_current_context
from ._event import (
    build_event,
    classify_exception,
    extract_reasoning_effort,
    extract_status_code,
    request_uses_structured_output,
    request_uses_tools,
)
from ._exporter import _BaseExporter

logger = logging.getLogger("ashline")

_in_flight: ContextVar[bool] = ContextVar("ashline_in_flight", default=False)

UsageTuple = tuple[int, int, int | None, int | None]
UsageExtractor = Callable[[Any], UsageTuple | None]
ModelExtractor = Callable[[Any], str | None]


def _extract_reasoning_tokens(response: Any) -> int | None:
    """Read known provider usage counters only; response content is never inspected."""
    try:
        usage = getattr(response, "usage", None)
        if usage is not None:
            for details_name in ("completion_tokens_details", "output_tokens_details"):
                details = getattr(usage, details_name, None)
                value = getattr(details, "reasoning_tokens", None) if details is not None else None
                if isinstance(value, int) and not isinstance(value, bool) and value >= 0:
                    return value
        metadata = getattr(response, "usage_metadata", None)
        value = getattr(metadata, "thoughts_token_count", None) if metadata is not None else None
        if isinstance(value, int) and not isinstance(value, bool) and value >= 0:
            return value
    except Exception:
        return None
    return None


def _request_reasoning_effort(request: Mapping[str, Any] | None) -> str | None:
    if request is None:
        return None
    try:
        return extract_reasoning_effort(request)
    except Exception:
        return None


def _request_uses_tools(request: Mapping[str, Any] | None) -> bool | None:
    if request is None:
        return None
    try:
        return request_uses_tools(request)
    except Exception:
        return None


def _request_uses_structured_output(request: Mapping[str, Any] | None) -> bool | None:
    if request is None:
        return None
    try:
        return request_uses_structured_output(request)
    except Exception:
        return None


@dataclass(frozen=True, slots=True)
class _WrapConfig:
    app_id: str | None
    env: str | None
    team: str | None
    provider: str
    exporter: _BaseExporter
    sdk_provider: str | None = None
    is_instrument: bool = False


def latency_ms(start_ns: int) -> int:
    """Return elapsed monotonic duration in non-negative milliseconds."""
    return max(0, (time.monotonic_ns() - start_ns) // 1_000_000)


def safe_get_context() -> Mapping[str, str]:
    """Read current contextvars attribution state without raising."""
    try:
        return get_current_context()
    except Exception:
        logger.debug("ashline: failed to read context", exc_info=True)
        return {}


def safe_request_model(kwargs: dict[str, Any]) -> str | None:
    """Safely read ``kwargs['model']`` when it is a non-empty string."""
    try:
        raw = kwargs.get("model")
        return raw if isinstance(raw, str) and raw else None
    except Exception:
        return None


def _resolve_instrument_defaults(
    provider: str,
) -> tuple[str | None, str | None, str | None]:
    try:
        from ._instrument import get_instrument_defaults

        return get_instrument_defaults(provider)
    except Exception:
        logger.debug("ashline: failed to read instrument defaults", exc_info=True)
        return None, None, None


def safe_emit_event(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    model: str | None,
    tokens_in: int,
    tokens_out: int,
    tokens_cached: int | None,
    tokens_cache_write: int | None = None,
    is_stream: bool,
    outcome_status: str,
    status_code: int | None = None,
    tokens_reasoning: int | None = None,
    reasoning_effort: str | None = None,
    uses_tools: bool | None = None,
    uses_structured_output: bool | None = None,
    request_metadata: Mapping[str, Any] | None = None,
) -> None:
    """Build and emit a metadata-only usage event, swallowing exporter errors."""
    try:
        if config.is_instrument:
            wrap_app_id = wrap_env = wrap_team = None
            inst_app_id, inst_env, inst_team = config.app_id, config.env, config.team
        else:
            wrap_app_id, wrap_env, wrap_team = config.app_id, config.env, config.team
            inst_app_id, inst_env, inst_team = _resolve_instrument_defaults(
                config.sdk_provider or config.provider
            )
        event = build_event(
            ctx=ctx,
            wrap_app_id=wrap_app_id,
            wrap_env=wrap_env,
            wrap_team=wrap_team,
            inst_app_id=inst_app_id,
            inst_env=inst_env,
            inst_team=inst_team,
            provider=config.provider,
            model=model,
            tokens_in=tokens_in,
            tokens_out=tokens_out,
            tokens_cached=tokens_cached,
            tokens_cache_write=tokens_cache_write,
            latency_ms=latency_ms(start_ns),
            status_code=status_code,
            is_stream=is_stream,
            outcome_status=outcome_status,
            tokens_reasoning=tokens_reasoning,
            reasoning_effort=reasoning_effort or _request_reasoning_effort(request_metadata),
            uses_tools=(
                uses_tools if uses_tools is not None else _request_uses_tools(request_metadata)
            ),
            uses_structured_output=(
                uses_structured_output
                if uses_structured_output is not None
                else _request_uses_structured_output(request_metadata)
            ),
        )
        config.exporter.emit(event)
    except Exception:
        logger.debug("ashline: failed to emit usage event", exc_info=True)


def safe_emit_exception(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    model: str | None,
    is_stream: bool,
    exc: BaseException,
    outcome_status: str,
    usage: UsageTuple | None = None,
    tokens_reasoning: int | None = None,
) -> None:
    """Record a failed/timeout/cancelled call event without masking the exception."""
    try:
        status_code = extract_status_code(exc)
        if usage is not None:
            tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
        else:
            tokens_in, tokens_out, tokens_cached, tokens_cache_write = 0, 0, None, None
        safe_emit_event(
            config,
            ctx=ctx,
            start_ns=start_ns,
            model=model,
            tokens_in=tokens_in,
            tokens_out=tokens_out,
            tokens_cached=tokens_cached,
            tokens_cache_write=tokens_cache_write,
            is_stream=is_stream,
            outcome_status=outcome_status,
            status_code=status_code,
            tokens_reasoning=tokens_reasoning,
        )
    except Exception:
        logger.debug("ashline: failed to record exception event", exc_info=True)


def _emit_response_usage(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    request_model: str | None,
    response: Any,
    extract_usage: UsageExtractor,
    extract_model: ModelExtractor,
    missing_usage_msg: str,
    inspect_error_msg: str,
    request_metadata: Mapping[str, Any] | None = None,
    tokens_reasoning: int | None = None,
) -> None:
    try:
        usage = extract_usage(response)
        if usage is not None:
            tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
            model = extract_model(response) or request_model
            safe_emit_event(
                config,
                ctx=ctx,
                start_ns=start_ns,
                model=model,
                tokens_in=tokens_in,
                tokens_out=tokens_out,
                tokens_cached=tokens_cached,
                tokens_cache_write=tokens_cache_write,
                is_stream=False,
                outcome_status="success",
                tokens_reasoning=tokens_reasoning,
                reasoning_effort=_request_reasoning_effort(request_metadata),
                uses_tools=(
                    request_uses_tools(request_metadata) if request_metadata is not None else None
                ),
                uses_structured_output=(
                    request_uses_structured_output(request_metadata)
                    if request_metadata is not None
                    else None
                ),
                request_metadata=request_metadata,
            )
        else:
            logger.debug(missing_usage_msg)
    except Exception:
        logger.debug(inspect_error_msg, exc_info=True)


def invoke_sync(
    config: _WrapConfig,
    fn: Callable[..., Any],
    args: tuple[Any, ...],
    kwargs: dict[str, Any],
    *,
    request_model: str | None,
    is_stream: bool,
    extract_usage: UsageExtractor,
    extract_model: ModelExtractor,
    wrap_stream: Callable[[Any, Mapping[str, str], int, str | None], Any] | None = None,
    missing_usage_msg: str = "ashline: response missing usage; skipping event",
    inspect_error_msg: str = "ashline: failed to inspect response",
    request_metadata: Mapping[str, Any] | None = None,
    reasoning_extractor: Callable[[Any], int | None] | None = None,
) -> Any:
    """Invoke a sync provider call with uniform timing, fail-open capture, and streaming wrap."""
    if _in_flight.get():
        return fn(*args, **kwargs)
    start_ns = time.monotonic_ns()
    ctx = safe_get_context()
    token = _in_flight.set(True)
    try:
        response = fn(*args, **kwargs)
    except Exception as exc:
        safe_emit_exception(
            config,
            ctx=ctx,
            start_ns=start_ns,
            model=request_model,
            is_stream=is_stream,
            exc=exc,
            outcome_status=classify_exception(exc),
        )
        raise
    finally:
        _in_flight.reset(token)

    if is_stream and wrap_stream is not None:
        try:
            wrapped = wrap_stream(response, ctx, start_ns, request_model)
            state = getattr(wrapped, "_ashline_state", None)
            if state is not None and hasattr(state, "_request_metadata"):
                state._request_metadata = (
                    request_metadata if request_metadata is not None else kwargs
                )
            return wrapped
        except Exception:
            logger.debug("ashline: failed to wrap sync stream", exc_info=True)
            return response

    _emit_response_usage(
        config,
        ctx=ctx,
        start_ns=start_ns,
        request_model=request_model,
        response=response,
        extract_usage=extract_usage,
        extract_model=extract_model,
        missing_usage_msg=missing_usage_msg,
        inspect_error_msg=inspect_error_msg,
        request_metadata=request_metadata if request_metadata is not None else kwargs,
        tokens_reasoning=(
            reasoning_extractor(response)
            if reasoning_extractor is not None
            else _extract_reasoning_tokens(response)
        ),
    )
    return response


async def invoke_async(
    config: _WrapConfig,
    fn: Callable[..., Any],
    args: tuple[Any, ...],
    kwargs: dict[str, Any],
    *,
    request_model: str | None,
    is_stream: bool,
    extract_usage: UsageExtractor,
    extract_model: ModelExtractor,
    wrap_stream: Callable[[Any, Mapping[str, str], int, str | None], Any] | None = None,
    missing_usage_msg: str = "ashline: response missing usage; skipping event",
    inspect_error_msg: str = "ashline: failed to inspect response",
    request_metadata: Mapping[str, Any] | None = None,
    reasoning_extractor: Callable[[Any], int | None] | None = None,
) -> Any:
    """Invoke an async provider call with uniform timing, cancellation, and streaming wrap."""
    if _in_flight.get():
        return await fn(*args, **kwargs)
    start_ns = time.monotonic_ns()
    ctx = safe_get_context()
    token = _in_flight.set(True)
    try:
        response = await fn(*args, **kwargs)
    except asyncio.CancelledError as exc:
        safe_emit_exception(
            config,
            ctx=ctx,
            start_ns=start_ns,
            model=request_model,
            is_stream=is_stream,
            exc=exc,
            outcome_status="cancelled",
        )
        raise
    except Exception as exc:
        safe_emit_exception(
            config,
            ctx=ctx,
            start_ns=start_ns,
            model=request_model,
            is_stream=is_stream,
            exc=exc,
            outcome_status=classify_exception(exc),
        )
        raise
    finally:
        _in_flight.reset(token)

    if is_stream and wrap_stream is not None:
        try:
            wrapped = wrap_stream(response, ctx, start_ns, request_model)
            state = getattr(wrapped, "_ashline_state", None)
            if state is not None and hasattr(state, "_request_metadata"):
                state._request_metadata = (
                    request_metadata if request_metadata is not None else kwargs
                )
            return wrapped
        except Exception:
            logger.debug("ashline: failed to wrap async stream", exc_info=True)
            return response

    _emit_response_usage(
        config,
        ctx=ctx,
        start_ns=start_ns,
        request_model=request_model,
        response=response,
        extract_usage=extract_usage,
        extract_model=extract_model,
        missing_usage_msg=missing_usage_msg,
        inspect_error_msg=inspect_error_msg,
        request_metadata=request_metadata if request_metadata is not None else kwargs,
        tokens_reasoning=(
            reasoning_extractor(response)
            if reasoning_extractor is not None
            else _extract_reasoning_tokens(response)
        ),
    )
    return response


class _BaseClientProxy:
    """Transparent base client proxy forwarding context management and attributes."""

    def __init__(self, client: Any, config: _WrapConfig, is_async: bool) -> None:
        self._ashline_client = client
        self._ashline_config = config
        self._ashline_is_async = is_async

    def __enter__(self) -> Any:
        enter = getattr(self._ashline_client, "__enter__", None)
        if callable(enter):
            enter()
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> Any:
        exit_fn = getattr(self._ashline_client, "__exit__", None)
        if callable(exit_fn):
            return exit_fn(exc_type, exc, tb)
        return None

    async def __aenter__(self) -> Any:
        enter = getattr(self._ashline_client, "__aenter__", None)
        if callable(enter):
            await enter()
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> Any:
        exit_fn = getattr(self._ashline_client, "__aexit__", None)
        if callable(exit_fn):
            return await exit_fn(exc_type, exc, tb)
        return None

    def __getattr__(self, name: str) -> Any:
        attr = getattr(self._ashline_client, name)
        if name in ("with_options", "copy") and callable(attr):

            def _rewrap(*args: Any, **kwargs: Any) -> Any:
                derived = attr(*args, **kwargs)
                if derived is None or isinstance(derived, _BaseClientProxy):
                    return derived
                return self.__class__(derived, self._ashline_config, self._ashline_is_async)

            return _rewrap
        return attr

    def __repr__(self) -> str:
        return f"<ashline wrapped {self._ashline_client!r}>"
