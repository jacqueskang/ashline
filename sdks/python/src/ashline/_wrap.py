"""Lightweight transparent wrappers for OpenAI and AsyncOpenAI clients."""

from __future__ import annotations

import asyncio
import inspect
import logging
import os
import sys
import time
from collections.abc import Mapping
from dataclasses import dataclass
from types import TracebackType
from typing import Any, Literal, TypeVar

from ._context import get_current_context
from ._event import (
    build_event,
    classify_exception,
    extract_model,
    extract_status_code,
    extract_usage,
    normalize_provider,
)
from ._exporter import _BaseExporter, build_exporter

logger = logging.getLogger("ashline")

T = TypeVar("T")


@dataclass(frozen=True, slots=True)
class _WrapConfig:
    app_id: str | None
    env: str | None
    team: str | None
    provider: str
    exporter: _BaseExporter


def _detect_openai_client(client: Any) -> Literal["sync", "async"]:
    openai_mod = sys.modules.get("openai")
    if openai_mod is not None:
        async_cls = getattr(openai_mod, "AsyncOpenAI", None)
        if isinstance(async_cls, type) and isinstance(client, async_cls):
            return "async"
        sync_cls = getattr(openai_mod, "OpenAI", None)
        if isinstance(sync_cls, type) and isinstance(client, sync_cls):
            return "sync"

    raise TypeError(
        "ashline.wrap() only supports openai.OpenAI and openai.AsyncOpenAI "
        f"clients; got {type(client).__name__}"
    )


def _latency_ms(start_ns: int) -> int:
    return max(0, (time.monotonic_ns() - start_ns) // 1_000_000)


def _safe_get_context() -> Mapping[str, str]:
    try:
        return get_current_context()
    except Exception:
        logger.debug("ashline: failed to read context", exc_info=True)
        return {}


def _safe_request_model(kwargs: dict[str, Any]) -> str | None:
    try:
        raw = kwargs.get("model")
        return raw if isinstance(raw, str) and raw else None
    except Exception:
        return None


def _safe_emit_event(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    model: str | None,
    tokens_in: int,
    tokens_out: int,
    tokens_cached: int | None,
    is_stream: bool,
    outcome_status: str,
    status_code: int | None = None,
) -> None:
    try:
        event = build_event(
            ctx=ctx,
            wrap_app_id=config.app_id,
            wrap_env=config.env,
            wrap_team=config.team,
            provider=config.provider,
            model=model,
            tokens_in=tokens_in,
            tokens_out=tokens_out,
            tokens_cached=tokens_cached,
            latency_ms=_latency_ms(start_ns),
            status_code=status_code,
            is_stream=is_stream,
            outcome_status=outcome_status,
        )
        config.exporter.emit(event)
    except Exception:
        logger.debug("ashline: failed to emit usage event", exc_info=True)


def _safe_emit_exception(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    model: str | None,
    is_stream: bool,
    exc: BaseException,
    outcome_status: str,
    usage: tuple[int, int, int | None] | None = None,
) -> None:
    try:
        status_code = extract_status_code(exc)
        tokens_in, tokens_out, tokens_cached = usage if usage is not None else (0, 0, None)
        _safe_emit_event(
            config,
            ctx=ctx,
            start_ns=start_ns,
            model=model,
            tokens_in=tokens_in,
            tokens_out=tokens_out,
            tokens_cached=tokens_cached,
            is_stream=is_stream,
            outcome_status=outcome_status,
            status_code=status_code,
        )
    except Exception:
        logger.debug("ashline: failed to record exception event", exc_info=True)


class _StreamState:
    __slots__ = ("_config", "_ctx", "_start_ns", "_model", "_usage", "_finalized")

    def __init__(
        self,
        config: _WrapConfig,
        ctx: Mapping[str, str],
        start_ns: int,
        request_model: str | None,
    ) -> None:
        self._config = config
        self._ctx = ctx
        self._start_ns = start_ns
        self._model = request_model
        self._usage: tuple[int, int, int | None] | None = None
        self._finalized = False

    def observe(self, chunk: Any) -> None:
        try:
            model = extract_model(chunk)
            if model is not None:
                self._model = model
            usage = extract_usage(chunk)
            if usage is not None:
                self._usage = usage
        except Exception:
            logger.debug("ashline: failed to inspect stream chunk", exc_info=True)

    def finalize_success(self) -> None:
        if self._finalized:
            return
        self._finalized = True
        if self._usage is None:
            logger.debug("ashline: streaming response ended without usage; skipping event")
            return
        tokens_in, tokens_out, tokens_cached = self._usage
        _safe_emit_event(
            self._config,
            ctx=self._ctx,
            start_ns=self._start_ns,
            model=self._model,
            tokens_in=tokens_in,
            tokens_out=tokens_out,
            tokens_cached=tokens_cached,
            is_stream=True,
            outcome_status="success",
        )

    def finalize_error(self, exc: BaseException, outcome_status: str) -> None:
        if self._finalized:
            return
        self._finalized = True
        _safe_emit_exception(
            self._config,
            ctx=self._ctx,
            start_ns=self._start_ns,
            model=self._model,
            is_stream=True,
            exc=exc,
            outcome_status=outcome_status,
            usage=self._usage,
        )


class _SyncStreamProxy:
    def __init__(self, stream: Any, state: _StreamState) -> None:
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
    def __init__(self, stream: Any, state: _StreamState) -> None:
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


class _SyncCompletionsProxy:
    def __init__(self, completions: Any, config: _WrapConfig) -> None:
        self._ashline_completions = completions
        self._ashline_config = config

    def create(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        is_stream = kwargs.get("stream") is True
        try:
            response = self._ashline_completions.create(*args, **kwargs)
        except Exception as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=is_stream,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise

        if is_stream:
            state = _StreamState(self._ashline_config, ctx, start_ns, request_model)
            return _SyncStreamProxy(response, state)

        try:
            usage = extract_usage(response)
            if usage is not None:
                tokens_in, tokens_out, tokens_cached = usage
                model = extract_model(response) or request_model
                _safe_emit_event(
                    self._ashline_config,
                    ctx=ctx,
                    start_ns=start_ns,
                    model=model,
                    tokens_in=tokens_in,
                    tokens_out=tokens_out,
                    tokens_cached=tokens_cached,
                    is_stream=False,
                    outcome_status="success",
                )
            else:
                logger.debug("ashline: completion response missing usage; skipping event")
        except Exception:
            logger.debug("ashline: failed to inspect completion response", exc_info=True)
        return response

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_completions, name)


class _AsyncCompletionsProxy:
    def __init__(self, completions: Any, config: _WrapConfig) -> None:
        self._ashline_completions = completions
        self._ashline_config = config

    async def create(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        is_stream = kwargs.get("stream") is True
        try:
            response = await self._ashline_completions.create(*args, **kwargs)
        except asyncio.CancelledError as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=is_stream,
                exc=exc,
                outcome_status="cancelled",
            )
            raise
        except Exception as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=is_stream,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise

        if is_stream:
            state = _StreamState(self._ashline_config, ctx, start_ns, request_model)
            return _AsyncStreamProxy(response, state)

        try:
            usage = extract_usage(response)
            if usage is not None:
                tokens_in, tokens_out, tokens_cached = usage
                model = extract_model(response) or request_model
                _safe_emit_event(
                    self._ashline_config,
                    ctx=ctx,
                    start_ns=start_ns,
                    model=model,
                    tokens_in=tokens_in,
                    tokens_out=tokens_out,
                    tokens_cached=tokens_cached,
                    is_stream=False,
                    outcome_status="success",
                )
            else:
                logger.debug("ashline: completion response missing usage; skipping event")
        except Exception:
            logger.debug("ashline: failed to inspect completion response", exc_info=True)
        return response

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_completions, name)


class _ChatProxy:
    def __init__(self, chat: Any, config: _WrapConfig, is_async: bool) -> None:
        self._ashline_chat = chat
        self._ashline_config = config
        self._ashline_is_async = is_async
        self._ashline_completions_proxy: Any = None

    @property
    def completions(self) -> Any:
        if self._ashline_completions_proxy is None:
            raw = self._ashline_chat.completions
            if self._ashline_is_async:
                self._ashline_completions_proxy = _AsyncCompletionsProxy(raw, self._ashline_config)
            else:
                self._ashline_completions_proxy = _SyncCompletionsProxy(raw, self._ashline_config)
        return self._ashline_completions_proxy

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_chat, name)


class _ClientProxy:
    def __init__(self, client: Any, config: _WrapConfig, is_async: bool) -> None:
        self._ashline_client = client
        self._ashline_config = config
        self._ashline_is_async = is_async
        self._ashline_chat_proxy: _ChatProxy | None = None

    @property
    def chat(self) -> _ChatProxy:
        if self._ashline_chat_proxy is None:
            self._ashline_chat_proxy = _ChatProxy(
                self._ashline_client.chat,
                self._ashline_config,
                self._ashline_is_async,
            )
        return self._ashline_chat_proxy

    def __enter__(self) -> _ClientProxy:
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

    async def __aenter__(self) -> _ClientProxy:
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
        return getattr(self._ashline_client, name)

    def __repr__(self) -> str:
        return f"<ashline wrapped {self._ashline_client!r}>"


def wrap(
    client: T,
    *,
    app_id: str | None = None,
    env: str | None = None,
    team: str | None = None,
    provider: str | None = None,
    exporter: Literal["file", "stdout"] | None = None,
    log_path: str | os.PathLike[str] | None = None,
) -> T:
    """Wrap an ``openai.OpenAI`` or ``openai.AsyncOpenAI`` client for usage tracking.

    Returns a lightweight proxy object that delegates all attributes and request
    parameters unchanged, emitting metadata-only events conforming to
    ``schema/event.v1.json``.
    """
    client_kind = _detect_openai_client(client)
    resolved_provider = normalize_provider(provider)
    resolved_exporter = build_exporter(exporter=exporter, log_path=log_path)
    config = _WrapConfig(
        app_id=app_id,
        env=env,
        team=team,
        provider=resolved_provider,
        exporter=resolved_exporter,
    )
    return _ClientProxy(client, config, is_async=(client_kind == "async"))  # type: ignore[return-value]
