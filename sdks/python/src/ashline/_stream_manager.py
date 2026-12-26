"""Generic sync/async context-manager proxies for ``stream()`` APIs with final usage lookup."""

from __future__ import annotations

import inspect
import logging
import time
from collections.abc import Callable, Mapping
from types import TracebackType
from typing import Any

from ._core import (
    UsageExtractor,
    _in_flight,
    _WrapConfig,
    safe_emit_event,
    safe_emit_exception,
    safe_get_context,
    safe_request_model,
)
from ._event import (
    classify_exception,
    extract_model,
    extract_reasoning_effort,
    request_uses_structured_output,
    request_uses_tools,
)

logger = logging.getLogger("ashline")


def _emit_final_stream_event(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    request_model: str | None,
    final_obj: Any,
    extract_usage: UsageExtractor,
    label: str,
    request_metadata: Mapping[str, Any] | None = None,
    reasoning_extractor: Callable[[Any], int | None] | None = None,
) -> None:
    usage = extract_usage(final_obj)
    if usage is None:
        logger.debug("ashline: %s stream final result missing usage; skipping event", label)
        return
    tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
    model = extract_model(final_obj) or request_model
    safe_emit_event(
        config,
        ctx=ctx,
        start_ns=start_ns,
        model=model,
        tokens_in=tokens_in,
        tokens_out=tokens_out,
        tokens_cached=tokens_cached,
        tokens_cache_write=tokens_cache_write,
        is_stream=True,
        outcome_status="success",
        tokens_reasoning=(
            reasoning_extractor(final_obj) if reasoning_extractor is not None else None
        ),
        reasoning_effort=(
            extract_reasoning_effort(request_metadata) if request_metadata is not None else None
        ),
        uses_tools=request_uses_tools(request_metadata) if request_metadata is not None else None,
        uses_structured_output=(
            request_uses_structured_output(request_metadata)
            if request_metadata is not None
            else None
        ),
    )


class _SyncFinalStreamManagerProxy:
    def __init__(
        self,
        manager: Any,
        config: _WrapConfig,
        ctx: Mapping[str, str],
        start_ns: int,
        request_model: str | None,
        *,
        final_attr: str,
        extract_usage: UsageExtractor,
        label: str,
        request_metadata: Mapping[str, Any] | None = None,
        reasoning_extractor: Callable[[Any], int | None] | None = None,
    ) -> None:
        self._ashline_manager = manager
        self._ashline_config = config
        self._ashline_ctx = ctx
        self._ashline_start_ns = start_ns
        self._ashline_request_model = request_model
        self._ashline_final_attr = final_attr
        self._ashline_extract_usage = extract_usage
        self._ashline_label = label
        self._ashline_request_metadata = request_metadata
        self._ashline_reasoning_extractor = reasoning_extractor
        self._ashline_stream: Any = None

    def __enter__(self) -> Any:
        token = _in_flight.set(True)
        try:
            stream = self._ashline_manager.__enter__()
        except BaseException as exc:
            safe_emit_exception(
                self._ashline_config,
                ctx=self._ashline_ctx,
                start_ns=self._ashline_start_ns,
                model=self._ashline_request_model,
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise
        finally:
            _in_flight.reset(token)
        self._ashline_stream = stream
        return stream

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> Any:
        exit_fn = getattr(self._ashline_manager, "__exit__", None)
        try:
            if callable(exit_fn):
                return exit_fn(exc_type, exc, tb)
            return None
        finally:
            if exc is not None:
                safe_emit_exception(
                    self._ashline_config,
                    ctx=self._ashline_ctx,
                    start_ns=self._ashline_start_ns,
                    model=self._ashline_request_model,
                    is_stream=True,
                    exc=exc,
                    outcome_status=classify_exception(exc),
                )
            else:
                try:
                    get_final = getattr(self._ashline_stream, self._ashline_final_attr, None)
                    if callable(get_final):
                        _emit_final_stream_event(
                            self._ashline_config,
                            ctx=self._ashline_ctx,
                            start_ns=self._ashline_start_ns,
                            request_model=self._ashline_request_model,
                            final_obj=get_final(),
                            extract_usage=self._ashline_extract_usage,
                            label=self._ashline_label,
                            request_metadata=self._ashline_request_metadata,
                            reasoning_extractor=self._ashline_reasoning_extractor,
                        )
                    else:
                        logger.debug(
                            "ashline: %s stream lacks %s; skipping event",
                            self._ashline_label,
                            self._ashline_final_attr,
                        )
                except Exception:
                    logger.debug(
                        "ashline: failed to inspect %s final stream result",
                        self._ashline_label,
                        exc_info=True,
                    )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


class _AsyncFinalStreamManagerProxy:
    def __init__(
        self,
        manager: Any,
        config: _WrapConfig,
        ctx: Mapping[str, str],
        start_ns: int,
        request_model: str | None,
        *,
        final_attr: str,
        extract_usage: UsageExtractor,
        label: str,
        request_metadata: Mapping[str, Any] | None = None,
        reasoning_extractor: Callable[[Any], int | None] | None = None,
    ) -> None:
        self._ashline_manager = manager
        self._ashline_config = config
        self._ashline_ctx = ctx
        self._ashline_start_ns = start_ns
        self._ashline_request_model = request_model
        self._ashline_final_attr = final_attr
        self._ashline_extract_usage = extract_usage
        self._ashline_label = label
        self._ashline_request_metadata = request_metadata
        self._ashline_reasoning_extractor = reasoning_extractor
        self._ashline_stream: Any = None

    async def __aenter__(self) -> Any:
        token = _in_flight.set(True)
        try:
            stream = await self._ashline_manager.__aenter__()
        except BaseException as exc:
            safe_emit_exception(
                self._ashline_config,
                ctx=self._ashline_ctx,
                start_ns=self._ashline_start_ns,
                model=self._ashline_request_model,
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise
        finally:
            _in_flight.reset(token)
        self._ashline_stream = stream
        return stream

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> Any:
        exit_fn = getattr(self._ashline_manager, "__aexit__", None)
        try:
            if callable(exit_fn):
                return await exit_fn(exc_type, exc, tb)
            return None
        finally:
            if exc is not None:
                safe_emit_exception(
                    self._ashline_config,
                    ctx=self._ashline_ctx,
                    start_ns=self._ashline_start_ns,
                    model=self._ashline_request_model,
                    is_stream=True,
                    exc=exc,
                    outcome_status=classify_exception(exc),
                )
            else:
                try:
                    get_final = getattr(self._ashline_stream, self._ashline_final_attr, None)
                    if callable(get_final):
                        final_obj = get_final()
                        if inspect.isawaitable(final_obj):
                            final_obj = await final_obj
                        _emit_final_stream_event(
                            self._ashline_config,
                            ctx=self._ashline_ctx,
                            start_ns=self._ashline_start_ns,
                            request_model=self._ashline_request_model,
                            final_obj=final_obj,
                            extract_usage=self._ashline_extract_usage,
                            label=self._ashline_label,
                            request_metadata=self._ashline_request_metadata,
                            reasoning_extractor=self._ashline_reasoning_extractor,
                        )
                    else:
                        logger.debug(
                            "ashline: %s stream lacks %s; skipping event",
                            self._ashline_label,
                            self._ashline_final_attr,
                        )
                except Exception:
                    logger.debug(
                        "ashline: failed to inspect %s final stream result",
                        self._ashline_label,
                        exc_info=True,
                    )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


def open_stream_manager(
    target_or_fn: Any,
    config: _WrapConfig,
    args: tuple[Any, ...],
    kwargs: dict[str, Any],
    *,
    is_async: bool,
    final_attr: str,
    extract_usage: UsageExtractor,
    label: str,
    request_metadata: Mapping[str, Any] | None = None,
    reasoning_extractor: Callable[[Any], int | None] | None = None,
) -> Any:
    """Wrap a sync/async context-manager ``stream()`` call with reentrancy and fail-open guards."""
    stream_fn = target_or_fn if callable(target_or_fn) else target_or_fn.stream
    if _in_flight.get():
        return stream_fn(*args, **kwargs)
    start_ns = time.monotonic_ns()
    ctx = safe_get_context()
    request_model = safe_request_model(kwargs)
    token = _in_flight.set(True)
    try:
        manager = stream_fn(*args, **kwargs)
    except Exception as exc:
        safe_emit_exception(
            config,
            ctx=ctx,
            start_ns=start_ns,
            model=request_model,
            is_stream=True,
            exc=exc,
            outcome_status=classify_exception(exc),
        )
        raise
    finally:
        _in_flight.reset(token)
    proxy_cls = _AsyncFinalStreamManagerProxy if is_async else _SyncFinalStreamManagerProxy
    return proxy_cls(
        manager,
        config,
        ctx,
        start_ns,
        request_model,
        final_attr=final_attr,
        extract_usage=extract_usage,
        label=label,
        request_metadata=request_metadata,
        reasoning_extractor=reasoning_extractor,
    )
