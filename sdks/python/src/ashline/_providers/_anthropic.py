"""Anthropic client adapter (messages.create & messages.stream)."""

from __future__ import annotations

import sys
from typing import Any

from .._core import _BaseClientProxy, _WrapConfig, invoke_async, invoke_sync, safe_request_model
from .._event import extract_model
from .._stream import make_stream_wrapper
from .._stream_manager import open_stream_manager
from ._anthropic_stream import _AnthropicStreamState, extract_anthropic_usage


class _SyncAnthropicMessagesProxy:
    def __init__(self, messages: Any, config: _WrapConfig) -> None:
        self._ashline_messages = messages
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=extract_anthropic_usage,
            extract_model=extract_model,
            is_async=False,
            state_factory=_AnthropicStreamState,
            reasoning_extractor=None,
        )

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

    def stream(self, *args: Any, **kwargs: Any) -> Any:
        return open_stream_manager(
            self._ashline_messages,
            self._ashline_config,
            args,
            kwargs,
            is_async=False,
            final_attr="get_final_message",
            extract_usage=extract_anthropic_usage,
            label="anthropic",
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_messages, name)


class _AsyncAnthropicMessagesProxy:
    def __init__(self, messages: Any, config: _WrapConfig) -> None:
        self._ashline_messages = messages
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=extract_anthropic_usage,
            extract_model=extract_model,
            is_async=True,
            state_factory=_AnthropicStreamState,
            reasoning_extractor=None,
        )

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

    def stream(self, *args: Any, **kwargs: Any) -> Any:
        return open_stream_manager(
            self._ashline_messages,
            self._ashline_config,
            args,
            kwargs,
            is_async=True,
            final_attr="get_final_message",
            extract_usage=extract_anthropic_usage,
            label="anthropic",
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
