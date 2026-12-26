"""Anthropic client adapter (messages.create & messages.stream)."""

from __future__ import annotations

import inspect
import logging
import sys
import time
from collections.abc import Mapping
from types import TracebackType
from typing import Any

from .._core import (
    _BaseClientProxy,
    _in_flight,
    _WrapConfig,
    invoke_async,
    invoke_sync,
    safe_emit_exception,
    safe_get_context,
    safe_request_model,
)
from .._event import classify_exception, extract_model
from .._stream import _AsyncStreamProxy, _SyncStreamProxy
from ._anthropic_stream import (
    _AnthropicStreamState,
    _emit_final_message,
    extract_anthropic_usage,
)

logger = logging.getLogger("ashline")


def _finalize_sync_message_stream(
    config: _WrapConfig,
    ctx: Mapping[str, str],
    start_ns: int,
    request_model: str | None,
    stream: Any,
    exc: BaseException | None,
) -> None:
    if exc is not None:
        safe_emit_exception(
            config,
            ctx=ctx,
            start_ns=start_ns,
            model=request_model,
            is_stream=True,
            exc=exc,
            outcome_status=classify_exception(exc),
        )
        return
    try:
        get_final = getattr(stream, "get_final_message", None)
        if callable(get_final):
            _emit_final_message(
                config,
                ctx=ctx,
                start_ns=start_ns,
                request_model=request_model,
                final_message=get_final(),
            )
        else:
            logger.debug("ashline: anthropic stream lacks get_final_message; skipping event")
    except Exception:
        logger.debug("ashline: failed to inspect anthropic final message", exc_info=True)


class _SyncAnthropicMessageStreamProxy:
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
            _finalize_sync_message_stream(
                self._ashline_config,
                self._ashline_ctx,
                self._ashline_start_ns,
                self._ashline_request_model,
                self._ashline_stream,
                exc,
            )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


class _AsyncAnthropicMessageStreamProxy:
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
                    get_final = getattr(self._ashline_stream, "get_final_message", None)
                    if callable(get_final):
                        final_message = get_final()
                        if inspect.isawaitable(final_message):
                            final_message = await final_message
                        _emit_final_message(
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
                        "ashline: failed to inspect anthropic final message", exc_info=True
                    )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_manager, name)


def _open_anthropic_stream(
    messages: Any,
    config: _WrapConfig,
    args: tuple[Any, ...],
    kwargs: dict[str, Any],
    *,
    is_async: bool,
) -> Any:
    if _in_flight.get():
        return messages.stream(*args, **kwargs)
    start_ns = time.monotonic_ns()
    ctx = safe_get_context()
    request_model = safe_request_model(kwargs)
    token = _in_flight.set(True)
    try:
        manager = messages.stream(*args, **kwargs)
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
    proxy_cls = _AsyncAnthropicMessageStreamProxy if is_async else _SyncAnthropicMessageStreamProxy
    return proxy_cls(manager, config, ctx, start_ns, request_model)


class _SyncAnthropicMessagesProxy:
    def __init__(self, messages: Any, config: _WrapConfig) -> None:
        self._ashline_messages = messages
        self._ashline_config = config

    def _wrap_stream(
        self, response: Any, ctx: Mapping[str, str], start_ns: int, request_model: str | None
    ) -> _SyncStreamProxy:
        state = _AnthropicStreamState(self._ashline_config, ctx, start_ns, request_model)
        return _SyncStreamProxy(response, state)

    def create(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_messages.create,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=kwargs.get("stream") is True,
            extract_usage=extract_anthropic_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: anthropic message missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect anthropic message",
        )

    def stream(self, *args: Any, **kwargs: Any) -> _SyncAnthropicMessageStreamProxy:
        return _open_anthropic_stream(  # type: ignore[no-any-return]
            self._ashline_messages, self._ashline_config, args, kwargs, is_async=False
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_messages, name)


class _AsyncAnthropicMessagesProxy:
    def __init__(self, messages: Any, config: _WrapConfig) -> None:
        self._ashline_messages = messages
        self._ashline_config = config

    def _wrap_stream(
        self, response: Any, ctx: Mapping[str, str], start_ns: int, request_model: str | None
    ) -> _AsyncStreamProxy:
        state = _AnthropicStreamState(self._ashline_config, ctx, start_ns, request_model)
        return _AsyncStreamProxy(response, state)

    async def create(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_messages.create,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=kwargs.get("stream") is True,
            extract_usage=extract_anthropic_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: anthropic message missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect anthropic message",
        )

    def stream(self, *args: Any, **kwargs: Any) -> _AsyncAnthropicMessageStreamProxy:
        return _open_anthropic_stream(  # type: ignore[no-any-return]
            self._ashline_messages, self._ashline_config, args, kwargs, is_async=True
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_messages, name)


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


class AnthropicAdapter:
    """Adapter detecting and wrapping ``anthropic.Anthropic`` / ``AsyncAnthropic``."""

    def detect(self, client: Any) -> tuple[str, bool] | None:
        mod = sys.modules.get("anthropic")
        if mod is None:
            return None
        async_cls = getattr(mod, "AsyncAnthropic", None)
        if isinstance(async_cls, type) and isinstance(client, async_cls):
            return "anthropic", True
        sync_cls = getattr(mod, "Anthropic", None)
        if isinstance(sync_cls, type) and isinstance(client, sync_cls):
            return "anthropic", False
        return None

    def wrap(self, client: Any, config: _WrapConfig, is_async: bool) -> Any:
        return _AnthropicClientProxy(client, config, is_async=is_async)
