"""Generic sync/async stream proxies and callback-driven usage observer."""

from __future__ import annotations

import asyncio
import inspect
import logging
from collections.abc import Callable, Mapping
from types import TracebackType
from typing import Any, Protocol

from ._core import (
    ModelExtractor,
    UsageExtractor,
    UsageTuple,
    _request_reasoning_effort,
    _request_uses_structured_output,
    _request_uses_tools,
    _WrapConfig,
    safe_emit_event,
    safe_emit_exception,
)
from ._event import classify_exception

logger = logging.getLogger("ashline")


class _StreamObserver(Protocol):
    def observe(self, chunk: Any) -> None: ...

    def finalize_success(self) -> None: ...

    def finalize_error(self, exc: BaseException, outcome_status: str) -> None: ...


class _UsageStreamState:
    """Tracks model and final usage across streamed chunks using injected extractors."""

    __slots__ = (
        "_config",
        "_ctx",
        "_start_ns",
        "_model",
        "_usage",
        "_tokens_reasoning",
        "_finalized",
        "_extract_usage",
        "_extract_model",
        "_missing_msg",
        "_reasoning_extractor",
        "_last_chunk",
        "_request_metadata",
    )

    def __init__(
        self,
        config: _WrapConfig,
        ctx: Mapping[str, str],
        start_ns: int,
        request_model: str | None,
        *,
        extract_usage: UsageExtractor,
        extract_model: ModelExtractor,
        reasoning_extractor: Callable[[Any], int | None] | None = None,
        request_metadata: Mapping[str, Any] | None = None,
        missing_msg: str = "ashline: streaming response ended without usage; skipping event",
    ) -> None:
        self._config = config
        self._ctx = ctx
        self._start_ns = start_ns
        self._model = request_model
        self._usage: UsageTuple | None = None
        self._tokens_reasoning: int | None = None
        self._finalized = False
        self._extract_usage = extract_usage
        self._extract_model = extract_model
        self._missing_msg = missing_msg
        self._reasoning_extractor = reasoning_extractor
        self._last_chunk = None
        self._request_metadata = request_metadata

    def observe(self, chunk: Any) -> None:
        try:
            model = self._extract_model(chunk)
            if model is not None:
                self._model = model
            usage = self._extract_usage(chunk)
            if usage is not None:
                self._usage = usage
            if self._reasoning_extractor is not None:
                reasoning = self._reasoning_extractor(chunk)
                if reasoning is not None:
                    self._tokens_reasoning = reasoning
            self._last_chunk = chunk
        except Exception:
            logger.debug("ashline: failed to inspect stream chunk", exc_info=True)

    def finalize_success(self) -> None:
        if self._finalized:
            return
        self._finalized = True
        if self._usage is None:
            logger.debug(self._missing_msg)
            return
        tokens_in, tokens_out, tokens_cached, tokens_cache_write = self._usage
        safe_emit_event(
            self._config,
            ctx=self._ctx,
            start_ns=self._start_ns,
            model=self._model,
            tokens_in=tokens_in,
            tokens_out=tokens_out,
            tokens_cached=tokens_cached,
            tokens_cache_write=tokens_cache_write,
            is_stream=True,
            outcome_status="success",
            tokens_reasoning=self._tokens_reasoning,
            request_metadata=self._request_metadata,
            reasoning_effort=_request_reasoning_effort(self._request_metadata),
            uses_tools=_request_uses_tools(self._request_metadata),
            uses_structured_output=_request_uses_structured_output(self._request_metadata),
        )

    def finalize_error(self, exc: BaseException, outcome_status: str) -> None:
        if self._finalized:
            return
        self._finalized = True
        safe_emit_exception(
            self._config,
            ctx=self._ctx,
            start_ns=self._start_ns,
            model=self._model,
            is_stream=True,
            exc=exc,
            outcome_status=outcome_status,
            usage=self._usage,
            tokens_reasoning=self._tokens_reasoning,
        )


class _SyncStreamProxy:
    def __init__(self, stream: Any, state: _StreamObserver) -> None:
        self._ashline_stream = stream
        self._ashline_state = state
        self._ashline_iter: Any = None

    def __iter__(self) -> _SyncStreamProxy:
        return self

    def __next__(self) -> Any:
        if self._ashline_iter is None:
            self._ashline_iter = iter(self._ashline_stream)
        try:
            chunk = next(self._ashline_iter)
        except StopIteration:
            self._ashline_state.finalize_success()
            raise
        except Exception as exc:
            self._ashline_state.finalize_error(exc, classify_exception(exc))
            raise
        self._ashline_state.observe(chunk)
        return chunk

    def __enter__(self) -> _SyncStreamProxy:
        enter = getattr(self._ashline_stream, "__enter__", None)
        if callable(enter):
            enter()
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> Any:
        exit_fn = getattr(self._ashline_stream, "__exit__", None)
        try:
            if callable(exit_fn):
                return exit_fn(exc_type, exc, tb)
            return None
        finally:
            if exc is not None:
                self._ashline_state.finalize_error(exc, classify_exception(exc))
            else:
                self._ashline_state.finalize_success()

    def close(self) -> None:
        close_fn = getattr(self._ashline_stream, "close", None)
        try:
            if callable(close_fn):
                close_fn()
        finally:
            self._ashline_state.finalize_success()

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_stream, name)


class _AsyncStreamProxy:
    def __init__(self, stream: Any, state: _StreamObserver) -> None:
        self._ashline_stream = stream
        self._ashline_state = state
        self._ashline_iter: Any = None

    def __aiter__(self) -> _AsyncStreamProxy:
        return self

    async def __anext__(self) -> Any:
        if self._ashline_iter is None:
            self._ashline_iter = self._ashline_stream.__aiter__()
        try:
            chunk = await self._ashline_iter.__anext__()
        except StopAsyncIteration:
            self._ashline_state.finalize_success()
            raise
        except asyncio.CancelledError as exc:
            self._ashline_state.finalize_error(exc, "cancelled")
            raise
        except Exception as exc:
            self._ashline_state.finalize_error(exc, classify_exception(exc))
            raise
        self._ashline_state.observe(chunk)
        return chunk

    async def __aenter__(self) -> _AsyncStreamProxy:
        enter = getattr(self._ashline_stream, "__aenter__", None)
        if callable(enter):
            await enter()
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> Any:
        exit_fn = getattr(self._ashline_stream, "__aexit__", None)
        try:
            if callable(exit_fn):
                return await exit_fn(exc_type, exc, tb)
            return None
        finally:
            if exc is not None:
                self._ashline_state.finalize_error(exc, classify_exception(exc))
            else:
                self._ashline_state.finalize_success()

    async def _close_underlying(self, preferred: str, fallback: str) -> None:
        fn = getattr(self._ashline_stream, preferred, None)
        if not callable(fn):
            fn = getattr(self._ashline_stream, fallback, None)
        try:
            if callable(fn):
                result = fn()
                if inspect.isawaitable(result):
                    await result
        finally:
            self._ashline_state.finalize_success()

    async def aclose(self) -> None:
        await self._close_underlying("aclose", "close")

    async def close(self) -> None:
        await self._close_underlying("close", "aclose")

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_stream, name)


def make_stream_wrapper(
    config: _WrapConfig,
    *,
    extract_usage: UsageExtractor,
    extract_model: ModelExtractor,
    is_async: bool,
    state_factory: Callable[[_WrapConfig, Mapping[str, str], int, str | None], _StreamObserver]
    | None = None,
    reasoning_extractor: Callable[[Any], int | None] | None = None,
    request_metadata: Mapping[str, Any] | None = None,
) -> Callable[[Any, Mapping[str, str], int, str | None], Any]:
    """Return a stream-wrapping callback compatible with ``invoke_sync`` / ``invoke_async``."""

    def _wrap(
        response: Any, ctx: Mapping[str, str], start_ns: int, request_model: str | None
    ) -> Any:
        if state_factory is not None:
            state = state_factory(config, ctx, start_ns, request_model)
            if hasattr(state, "_request_metadata"):
                state._request_metadata = request_metadata
        else:
            state = _UsageStreamState(
                config,
                ctx,
                start_ns,
                request_model,
                extract_usage=extract_usage,
                extract_model=extract_model,
                request_metadata=request_metadata,
                reasoning_extractor=reasoning_extractor,
            )
        return _AsyncStreamProxy(response, state) if is_async else _SyncStreamProxy(response, state)

    return _wrap


def attach_stream_metadata(
    stream_proxy: Any,
    *,
    request_metadata: Mapping[str, Any] | None,
    reasoning_extractor: Callable[[Any], int | None] | None,
) -> None:
    """Attach whitelisted request selectors to the usage observer after proxy creation."""
    state = getattr(stream_proxy, "_ashline_state", None)
    if state is not None and hasattr(state, "_request_metadata"):
        state._request_metadata = request_metadata
    if isinstance(state, _UsageStreamState):
        state._reasoning_extractor = reasoning_extractor
    elif state is not None and hasattr(state, "_reasoning_extractor"):
        state._reasoning_extractor = reasoning_extractor
