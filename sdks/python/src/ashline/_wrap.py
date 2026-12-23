"""Lightweight transparent wrappers for OpenAI and Anthropic clients."""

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
from typing import Any, Literal, Protocol, TypeVar
from urllib.parse import urlparse

from ._context import get_current_context
from ._event import (
    build_event,
    classify_exception,
    extract_anthropic_usage,
    extract_anthropic_usage_fields,
    extract_google_genai_model,
    extract_google_genai_usage,
    extract_model,
    extract_responses_usage,
    extract_status_code,
    extract_usage,
    normalize_anthropic_usage,
    normalize_provider,
)
from ._exporter import _BaseExporter, build_exporter

logger = logging.getLogger("ashline")

T = TypeVar("T")

_ProviderKind = Literal["openai", "anthropic", "google"]
_ClientMode = Literal["sync", "async"]
_UsageTuple = tuple[int, int, int | None, int | None]

_BASE_URL_PROVIDER_HOSTS: tuple[tuple[str, str], ...] = (
    ("openai.com", "openai"),
    ("anthropic.com", "anthropic"),
    ("mistral.ai", "mistral"),
    ("deepseek.com", "deepseek"),
    ("x.ai", "xai"),
    ("generativelanguage.googleapis.com", "google"),
    ("aiplatform.googleapis.com", "google"),
    ("openrouter.ai", "openrouter"),
    ("groq.com", "groq"),
    ("together.xyz", "together"),
    ("fireworks.ai", "fireworks"),
    ("perplexity.ai", "perplexity"),
)


def _infer_provider_from_base_url(client: Any) -> str | None:
    try:
        raw = getattr(client, "base_url", None)
        if raw is None:
            return None
        url_str = str(raw).strip()
        if not url_str:
            return None
        host = (urlparse(url_str).hostname or "").lower()
        if not host:
            return None
        for domain, provider_name in _BASE_URL_PROVIDER_HOSTS:
            if host == domain or host.endswith("." + domain):
                return provider_name
        return None
    except Exception:
        logger.debug("ashline: failed to infer provider from base_url", exc_info=True)
        return None


@dataclass(frozen=True, slots=True)
class _WrapConfig:
    app_id: str | None
    env: str | None
    team: str | None
    provider: str
    exporter: _BaseExporter


class _StreamObserver(Protocol):
    def observe(self, chunk: Any) -> None: ...

    def finalize_success(self) -> None: ...

    def finalize_error(self, exc: BaseException, outcome_status: str) -> None: ...


def _detect_client(client: Any) -> tuple[_ProviderKind, _ClientMode]:
    openai_mod = sys.modules.get("openai")
    if openai_mod is not None:
        async_cls = getattr(openai_mod, "AsyncOpenAI", None)
        if isinstance(async_cls, type) and isinstance(client, async_cls):
            return "openai", "async"
        sync_cls = getattr(openai_mod, "OpenAI", None)
        if isinstance(sync_cls, type) and isinstance(client, sync_cls):
            return "openai", "sync"

    anthropic_mod = sys.modules.get("anthropic")
    if anthropic_mod is not None:
        async_cls = getattr(anthropic_mod, "AsyncAnthropic", None)
        if isinstance(async_cls, type) and isinstance(client, async_cls):
            return "anthropic", "async"
        sync_cls = getattr(anthropic_mod, "Anthropic", None)
        if isinstance(sync_cls, type) and isinstance(client, sync_cls):
            return "anthropic", "sync"

    for mod_name in ("google.genai", "google.genai.client"):
        genai_mod = sys.modules.get(mod_name)
        if genai_mod is not None:
            client_cls = getattr(genai_mod, "Client", None)
            if isinstance(client_cls, type) and isinstance(client, client_cls):
                return "google", "sync"

    raise TypeError(
        "ashline.wrap() only supports openai.OpenAI, openai.AsyncOpenAI, "
        "anthropic.Anthropic, anthropic.AsyncAnthropic, and google.genai.Client "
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


def _safe_google_request_model(args: tuple[Any, ...], kwargs: dict[str, Any]) -> str | None:
    model = _safe_request_model(kwargs)
    if model is not None:
        return model
    try:
        if args and isinstance(args[0], str) and args[0]:
            return args[0]
    except Exception:
        return None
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
    tokens_cache_write: int | None = None,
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
            tokens_cache_write=tokens_cache_write,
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
    usage: _UsageTuple | None = None,
) -> None:
    try:
        status_code = extract_status_code(exc)
        if usage is not None:
            tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
        else:
            tokens_in, tokens_out, tokens_cached, tokens_cache_write = 0, 0, None, None
        _safe_emit_event(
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
        )
    except Exception:
        logger.debug("ashline: failed to record exception event", exc_info=True)


class _StreamState:
    __slots__ = ("_config", "_ctx", "_start_ns", "_model", "_usage", "_finalized", "_mode")

    def __init__(
        self,
        config: _WrapConfig,
        ctx: Mapping[str, str],
        start_ns: int,
        request_model: str | None,
        *,
        mode: Literal["chat", "responses", "google"] = "chat",
    ) -> None:
        self._config = config
        self._ctx = ctx
        self._start_ns = start_ns
        self._model = request_model
        self._usage: _UsageTuple | None = None
        self._finalized = False
        self._mode = mode

    def observe(self, chunk: Any) -> None:
        try:
            if self._mode == "google":
                model = extract_google_genai_model(chunk)
                if model is not None:
                    self._model = model
                usage = extract_google_genai_usage(chunk)
                if usage is not None:
                    self._usage = (usage[0], usage[1], usage[2], None)
                return

            if self._mode == "responses":
                response = getattr(chunk, "response", None)
                if response is None:
                    return
                model = extract_model(response)
                if model is not None:
                    self._model = model
                usage = extract_responses_usage(response)
                if usage is not None:
                    self._usage = (usage[0], usage[1], usage[2], None)
                return

            model = extract_model(chunk)
            if model is not None:
                self._model = model
            usage = extract_usage(chunk)
            if usage is not None:
                self._usage = (usage[0], usage[1], usage[2], None)
        except Exception:
            logger.debug("ashline: failed to inspect stream chunk", exc_info=True)

    def finalize_success(self) -> None:
        if self._finalized:
            return
        self._finalized = True
        if self._usage is None:
            logger.debug("ashline: streaming response ended without usage; skipping event")
            return
        tokens_in, tokens_out, tokens_cached, tokens_cache_write = self._usage
        _safe_emit_event(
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


class _AnthropicStreamState:
    """Merges metadata-only fields across Anthropic ``message_start`` and ``message_delta``."""

    __slots__ = (
        "_config",
        "_ctx",
        "_start_ns",
        "_model",
        "_uncached_in",
        "_output_tokens",
        "_cache_read",
        "_cache_write",
        "_finalized",
    )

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
        self._uncached_in: int | None = None
        self._output_tokens: int | None = None
        self._cache_read: int | None = None
        self._cache_write: int | None = None
        self._finalized = False

    def _merge_usage(self, usage: Any) -> None:
        uncached_in, output_tokens, cache_read, cache_write = extract_anthropic_usage_fields(usage)
        if uncached_in is not None:
            self._uncached_in = uncached_in
        if output_tokens is not None:
            self._output_tokens = output_tokens
        if cache_read is not None:
            self._cache_read = cache_read
        if cache_write is not None:
            self._cache_write = cache_write

    def _current_usage(self) -> _UsageTuple | None:
        return normalize_anthropic_usage(
            self._uncached_in,
            self._output_tokens,
            self._cache_read,
            self._cache_write,
        )

    def observe(self, event: Any) -> None:
        try:
            event_type = getattr(event, "type", None)
            if event_type == "message_start":
                message = getattr(event, "message", None)
                if message is None:
                    return
                model = extract_model(message)
                if model is not None:
                    self._model = model
                usage = getattr(message, "usage", None)
                if usage is not None:
                    self._merge_usage(usage)
                return

            if event_type == "message_delta":
                usage = getattr(event, "usage", None)
                if usage is not None:
                    self._merge_usage(usage)
        except Exception:
            logger.debug("ashline: failed to inspect anthropic stream event", exc_info=True)

    def finalize_success(self) -> None:
        if self._finalized:
            return
        self._finalized = True
        usage = self._current_usage()
        if usage is None:
            logger.debug("ashline: anthropic stream ended without usage; skipping event")
            return
        tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
        _safe_emit_event(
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
            usage=self._current_usage(),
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


def _emit_final_anthropic_message(
    config: _WrapConfig,
    *,
    ctx: Mapping[str, str],
    start_ns: int,
    request_model: str | None,
    final_message: Any,
) -> None:
    usage = extract_anthropic_usage(final_message)
    if usage is None:
        logger.debug("ashline: anthropic stream final message missing usage; skipping event")
        return
    tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
    model = extract_model(final_message) or request_model
    _safe_emit_event(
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


class _SyncAnthropicMessageStreamProxy:
    """Transparent context manager proxy for ``anthropic.Anthropic.messages.stream``."""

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
        try:
            stream = self._ashline_manager.__enter__()
        except Exception as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=self._ashline_ctx,
                start_ns=self._ashline_start_ns,
                model=self._ashline_request_model,
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise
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
                _safe_emit_exception(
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
                    get_final = getattr(self._ashline_stream, "get_final_message", None)
                    if callable(get_final):
                        final_message = get_final()
                        _emit_final_anthropic_message(
                            self._ashline_config,
                            ctx=self._ashline_ctx,
                            start_ns=self._ashline_start_ns,
                            request_model=self._ashline_request_model,
                            final_message=final_message,
                        )
                    else:
                        logger.debug(
                            "ashline: anthropic stream lacks get_final_message; skipping event"
                        )
                except Exception:
                    logger.debug(
                        "ashline: failed to inspect anthropic final message",
                        exc_info=True,
                    )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


class _AsyncAnthropicMessageStreamProxy:
    """Transparent async context manager proxy for ``anthropic.AsyncAnthropic.messages.stream``."""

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
        try:
            stream = await self._ashline_manager.__aenter__()
        except BaseException as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=self._ashline_ctx,
                start_ns=self._ashline_start_ns,
                model=self._ashline_request_model,
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise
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
                _safe_emit_exception(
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
                    get_final = getattr(self._ashline_stream, "get_final_message", None)
                    if callable(get_final):
                        final_message = get_final()
                        if inspect.isawaitable(final_message):
                            final_message = await final_message
                        _emit_final_anthropic_message(
                            self._ashline_config,
                            ctx=self._ashline_ctx,
                            start_ns=self._ashline_start_ns,
                            request_model=self._ashline_request_model,
                            final_message=final_message,
                        )
                    else:
                        logger.debug(
                            "ashline: anthropic stream lacks get_final_message; skipping event"
                        )
                except Exception:
                    logger.debug(
                        "ashline: failed to inspect anthropic final message",
                        exc_info=True,
                    )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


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
            state = _StreamState(self._ashline_config, ctx, start_ns, request_model, mode="chat")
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
            state = _StreamState(self._ashline_config, ctx, start_ns, request_model, mode="chat")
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


class _SyncResponsesProxy:
    def __init__(self, responses: Any, config: _WrapConfig) -> None:
        self._ashline_responses = responses
        self._ashline_config = config

    def create(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        is_stream = kwargs.get("stream") is True
        try:
            response = self._ashline_responses.create(*args, **kwargs)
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
            state = _StreamState(
                self._ashline_config, ctx, start_ns, request_model, mode="responses"
            )
            return _SyncStreamProxy(response, state)

        try:
            usage = extract_responses_usage(response)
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
                logger.debug("ashline: responses API response missing usage; skipping event")
        except Exception:
            logger.debug("ashline: failed to inspect responses API response", exc_info=True)
        return response

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_responses, name)


class _AsyncResponsesProxy:
    def __init__(self, responses: Any, config: _WrapConfig) -> None:
        self._ashline_responses = responses
        self._ashline_config = config

    async def create(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        is_stream = kwargs.get("stream") is True
        try:
            response = await self._ashline_responses.create(*args, **kwargs)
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
            state = _StreamState(
                self._ashline_config, ctx, start_ns, request_model, mode="responses"
            )
            return _AsyncStreamProxy(response, state)

        try:
            usage = extract_responses_usage(response)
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
                logger.debug("ashline: responses API response missing usage; skipping event")
        except Exception:
            logger.debug("ashline: failed to inspect responses API response", exc_info=True)
        return response

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_responses, name)


class _SyncAnthropicMessagesProxy:
    def __init__(self, messages: Any, config: _WrapConfig) -> None:
        self._ashline_messages = messages
        self._ashline_config = config

    def create(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        is_stream = kwargs.get("stream") is True
        try:
            response = self._ashline_messages.create(*args, **kwargs)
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
            state = _AnthropicStreamState(self._ashline_config, ctx, start_ns, request_model)
            return _SyncStreamProxy(response, state)

        try:
            usage = extract_anthropic_usage(response)
            if usage is not None:
                tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
                model = extract_model(response) or request_model
                _safe_emit_event(
                    self._ashline_config,
                    ctx=ctx,
                    start_ns=start_ns,
                    model=model,
                    tokens_in=tokens_in,
                    tokens_out=tokens_out,
                    tokens_cached=tokens_cached,
                    tokens_cache_write=tokens_cache_write,
                    is_stream=False,
                    outcome_status="success",
                )
            else:
                logger.debug("ashline: anthropic message missing usage; skipping event")
        except Exception:
            logger.debug("ashline: failed to inspect anthropic message", exc_info=True)
        return response

    def stream(self, *args: Any, **kwargs: Any) -> _SyncAnthropicMessageStreamProxy:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        try:
            manager = self._ashline_messages.stream(*args, **kwargs)
        except Exception as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise
        return _SyncAnthropicMessageStreamProxy(
            manager, self._ashline_config, ctx, start_ns, request_model
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_messages, name)


class _AsyncAnthropicMessagesProxy:
    def __init__(self, messages: Any, config: _WrapConfig) -> None:
        self._ashline_messages = messages
        self._ashline_config = config

    async def create(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        is_stream = kwargs.get("stream") is True
        try:
            response = await self._ashline_messages.create(*args, **kwargs)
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
            state = _AnthropicStreamState(self._ashline_config, ctx, start_ns, request_model)
            return _AsyncStreamProxy(response, state)

        try:
            usage = extract_anthropic_usage(response)
            if usage is not None:
                tokens_in, tokens_out, tokens_cached, tokens_cache_write = usage
                model = extract_model(response) or request_model
                _safe_emit_event(
                    self._ashline_config,
                    ctx=ctx,
                    start_ns=start_ns,
                    model=model,
                    tokens_in=tokens_in,
                    tokens_out=tokens_out,
                    tokens_cached=tokens_cached,
                    tokens_cache_write=tokens_cache_write,
                    is_stream=False,
                    outcome_status="success",
                )
            else:
                logger.debug("ashline: anthropic message missing usage; skipping event")
        except Exception:
            logger.debug("ashline: failed to inspect anthropic message", exc_info=True)
        return response

    def stream(self, *args: Any, **kwargs: Any) -> _AsyncAnthropicMessageStreamProxy:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_request_model(kwargs)
        try:
            manager = self._ashline_messages.stream(*args, **kwargs)
        except Exception as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise
        return _AsyncAnthropicMessageStreamProxy(
            manager, self._ashline_config, ctx, start_ns, request_model
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_messages, name)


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


class _BaseClientProxy:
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
        return getattr(self._ashline_client, name)

    def __repr__(self) -> str:
        return f"<ashline wrapped {self._ashline_client!r}>"


class _ClientProxy(_BaseClientProxy):
    def __init__(self, client: Any, config: _WrapConfig, is_async: bool) -> None:
        super().__init__(client, config, is_async)
        self._ashline_chat_proxy: _ChatProxy | None = None
        self._ashline_responses_proxy: Any = None

    @property
    def chat(self) -> _ChatProxy:
        if self._ashline_chat_proxy is None:
            self._ashline_chat_proxy = _ChatProxy(
                self._ashline_client.chat,
                self._ashline_config,
                self._ashline_is_async,
            )
        return self._ashline_chat_proxy

    @property
    def responses(self) -> Any:
        if self._ashline_responses_proxy is None:
            raw = self._ashline_client.responses
            if self._ashline_is_async:
                self._ashline_responses_proxy = _AsyncResponsesProxy(raw, self._ashline_config)
            else:
                self._ashline_responses_proxy = _SyncResponsesProxy(raw, self._ashline_config)
        return self._ashline_responses_proxy


class _AnthropicClientProxy(_BaseClientProxy):
    def __init__(self, client: Any, config: _WrapConfig, is_async: bool) -> None:
        super().__init__(client, config, is_async)
        self._ashline_messages_proxy: Any = None

    @property
    def messages(self) -> Any:
        if self._ashline_messages_proxy is None:
            raw = self._ashline_client.messages
            if self._ashline_is_async:
                self._ashline_messages_proxy = _AsyncAnthropicMessagesProxy(
                    raw, self._ashline_config
                )
            else:
                self._ashline_messages_proxy = _SyncAnthropicMessagesProxy(
                    raw, self._ashline_config
                )
        return self._ashline_messages_proxy


class _SyncGoogleGenAIModelsProxy:
    def __init__(self, models: Any, config: _WrapConfig) -> None:
        self._ashline_models = models
        self._ashline_config = config

    def generate_content(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_google_request_model(args, kwargs)
        try:
            response = self._ashline_models.generate_content(*args, **kwargs)
        except Exception as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=False,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise

        try:
            usage = extract_google_genai_usage(response)
            if usage is not None:
                tokens_in, tokens_out, tokens_cached = usage
                model = extract_google_genai_model(response) or request_model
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
                logger.debug("ashline: google-genai response missing usage_metadata; skipping")
        except Exception:
            logger.debug("ashline: failed to inspect google-genai response", exc_info=True)
        return response

    def generate_content_stream(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_google_request_model(args, kwargs)
        try:
            response = self._ashline_models.generate_content_stream(*args, **kwargs)
        except Exception as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise

        state = _StreamState(self._ashline_config, ctx, start_ns, request_model, mode="google")
        return _SyncStreamProxy(response, state)

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_models, name)


class _AsyncGoogleGenAIModelsProxy:
    def __init__(self, models: Any, config: _WrapConfig) -> None:
        self._ashline_models = models
        self._ashline_config = config

    async def generate_content(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_google_request_model(args, kwargs)
        try:
            response = await self._ashline_models.generate_content(*args, **kwargs)
        except asyncio.CancelledError as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=False,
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
                is_stream=False,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise

        try:
            usage = extract_google_genai_usage(response)
            if usage is not None:
                tokens_in, tokens_out, tokens_cached = usage
                model = extract_google_genai_model(response) or request_model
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
                logger.debug("ashline: google-genai response missing usage_metadata; skipping")
        except Exception:
            logger.debug("ashline: failed to inspect google-genai response", exc_info=True)
        return response

    async def generate_content_stream(self, *args: Any, **kwargs: Any) -> Any:
        start_ns = time.monotonic_ns()
        ctx = _safe_get_context()
        request_model = _safe_google_request_model(args, kwargs)
        try:
            response = await self._ashline_models.generate_content_stream(*args, **kwargs)
        except asyncio.CancelledError as exc:
            _safe_emit_exception(
                self._ashline_config,
                ctx=ctx,
                start_ns=start_ns,
                model=request_model,
                is_stream=True,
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
                is_stream=True,
                exc=exc,
                outcome_status=classify_exception(exc),
            )
            raise

        state = _StreamState(self._ashline_config, ctx, start_ns, request_model, mode="google")
        return _AsyncStreamProxy(response, state)

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_models, name)


class _GoogleGenAIAioProxy:
    def __init__(self, aio: Any, config: _WrapConfig) -> None:
        self._ashline_aio = aio
        self._ashline_config = config
        self._ashline_models_proxy: _AsyncGoogleGenAIModelsProxy | None = None

    @property
    def models(self) -> _AsyncGoogleGenAIModelsProxy:
        if self._ashline_models_proxy is None:
            self._ashline_models_proxy = _AsyncGoogleGenAIModelsProxy(
                self._ashline_aio.models,
                self._ashline_config,
            )
        return self._ashline_models_proxy

    async def __aenter__(self) -> _GoogleGenAIAioProxy:
        enter = getattr(self._ashline_aio, "__aenter__", None)
        if callable(enter):
            await enter()
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> Any:
        exit_fn = getattr(self._ashline_aio, "__aexit__", None)
        if callable(exit_fn):
            return await exit_fn(exc_type, exc, tb)
        return None

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_aio, name)


class _GoogleGenAIClientProxy(_BaseClientProxy):
    def __init__(self, client: Any, config: _WrapConfig, is_async: bool) -> None:
        super().__init__(client, config, is_async)
        self._ashline_models_proxy: _SyncGoogleGenAIModelsProxy | None = None
        self._ashline_aio_proxy: _GoogleGenAIAioProxy | None = None

    @property
    def models(self) -> _SyncGoogleGenAIModelsProxy:
        if self._ashline_models_proxy is None:
            self._ashline_models_proxy = _SyncGoogleGenAIModelsProxy(
                self._ashline_client.models,
                self._ashline_config,
            )
        return self._ashline_models_proxy

    @property
    def aio(self) -> _GoogleGenAIAioProxy:
        if self._ashline_aio_proxy is None:
            self._ashline_aio_proxy = _GoogleGenAIAioProxy(
                self._ashline_client.aio,
                self._ashline_config,
            )
        return self._ashline_aio_proxy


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
    """Wrap an official OpenAI, Anthropic, or Google GenAI client for metadata-only tracking.

    Supports ``openai.OpenAI``, ``openai.AsyncOpenAI``, ``anthropic.Anthropic``,
    ``anthropic.AsyncAnthropic``, and ``google.genai.Client``. Automatically
    infers ``provider`` from ``client.base_url`` for known OpenAI-compatible
    hosts (such as Mistral, DeepSeek, xAI, Google Gemini, and OpenRouter) unless
    ``provider`` is explicitly passed. Returns a lightweight proxy object that
    delegates all attributes and request parameters unchanged, emitting
    metadata-only events conforming to ``schema/event.v1.json``.
    """
    provider_kind, client_mode = _detect_client(client)
    if provider is not None:
        resolved_provider = normalize_provider(provider)
    else:
        inferred = _infer_provider_from_base_url(client)
        resolved_provider = normalize_provider(inferred) if inferred is not None else provider_kind
    resolved_exporter = build_exporter(exporter=exporter, log_path=log_path)
    config = _WrapConfig(
        app_id=app_id,
        env=env,
        team=team,
        provider=resolved_provider,
        exporter=resolved_exporter,
    )
    is_async = client_mode == "async"
    if provider_kind == "anthropic":
        return _AnthropicClientProxy(client, config, is_async=is_async)  # type: ignore[return-value]
    if provider_kind == "google":
        return _GoogleGenAIClientProxy(client, config, is_async=False)  # type: ignore[return-value]
    return _ClientProxy(client, config, is_async=is_async)  # type: ignore[return-value]
