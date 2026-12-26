"""OpenAI Responses streaming context-manager proxies and usage extraction."""

from __future__ import annotations

import inspect
import logging
import time
from collections.abc import Mapping
from types import TracebackType
from typing import Any

from .._core import (
    UsageTuple,
    _in_flight,
    _WrapConfig,
    safe_emit_event,
    safe_emit_exception,
    safe_get_context,
    safe_request_model,
)
from .._event import classify_exception, extract_model, is_nonneg_int

logger = logging.getLogger("ashline")


def extract_responses_usage(obj: Any) -> UsageTuple | None:
    """Extract (tokens_in, tokens_out, tokens_cached, None) from an OpenAI Responses object."""
    if obj is None:
        return None
    usage = getattr(obj, "usage", None)
    if usage is None:
        return None

    input_tokens = getattr(usage, "input_tokens", None)
    output_tokens = getattr(usage, "output_tokens", None)
    if not is_nonneg_int(input_tokens) or not is_nonneg_int(output_tokens):
        return None

    tokens_cached: int | None = None
    input_details = getattr(usage, "input_tokens_details", None)
    if input_details is not None:
        cached = getattr(input_details, "cached_tokens", None)
        if is_nonneg_int(cached):
            tokens_cached = cached

    return input_tokens, output_tokens, tokens_cached, None


def _emit_responses_final(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    request_model: str | None,
    final_response: Any,
) -> None:
    usage = extract_responses_usage(final_response)
    if usage is None:
        logger.debug("ashline: openai responses stream final response missing usage; skipping")
        return
    tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
    model = extract_model(final_response) or request_model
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
    )


class _SyncResponsesStreamProxy:
    def __init__(
        self,
        manager: Any,
        config: _WrapConfig,
        ctx: Mapping[str, str],
        start_ns: int,
        request_model: str | None,
    ) -> None:
        self._ashline_manager = manager
        self._ashline_config = config
        self._ashline_ctx = ctx
        self._ashline_start_ns = start_ns
        self._ashline_request_model = request_model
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
                    get_final = getattr(self._ashline_stream, "get_final_response", None)
                    if callable(get_final):
                        _emit_responses_final(
                            self._ashline_config,
                            ctx=self._ashline_ctx,
                            start_ns=self._ashline_start_ns,
                            request_model=self._ashline_request_model,
                            final_response=get_final(),
                        )
                    else:
                        logger.debug(
                            "ashline: openai responses stream lacks get_final_response; skipping"
                        )
                except Exception:
                    logger.debug(
                        "ashline: failed to inspect openai final response", exc_info=True
                    )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


class _AsyncResponsesStreamProxy:
    def __init__(
        self,
        manager: Any,
        config: _WrapConfig,
        ctx: Mapping[str, str],
        start_ns: int,
        request_model: str | None,
    ) -> None:
        self._ashline_manager = manager
        self._ashline_config = config
        self._ashline_ctx = ctx
        self._ashline_start_ns = start_ns
        self._ashline_request_model = request_model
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
                    get_final = getattr(self._ashline_stream, "get_final_response", None)
                    if callable(get_final):
                        final_response = get_final()
                        if inspect.isawaitable(final_response):
                            final_response = await final_response
                        _emit_responses_final(
                            self._ashline_config,
                            ctx=self._ashline_ctx,
                            start_ns=self._ashline_start_ns,
                            request_model=self._ashline_request_model,
                            final_response=final_response,
                        )
                    else:
                        logger.debug(
                            "ashline: openai responses stream lacks get_final_response; skipping"
                        )
                except Exception:
                    logger.debug(
                        "ashline: failed to inspect openai final response", exc_info=True
                    )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


def _open_openai_responses_stream(
    responses_or_fn: Any,
    config: _WrapConfig,
    args: tuple[Any, ...],
    kwargs: dict[str, Any],
    *,
    is_async: bool,
) -> Any:
    stream_fn = responses_or_fn if callable(responses_or_fn) else responses_or_fn.stream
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
    proxy_cls = _AsyncResponsesStreamProxy if is_async else _SyncResponsesStreamProxy
    return proxy_cls(manager, config, ctx, start_ns, request_model)
