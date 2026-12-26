"""Mistral AI (``mistralai``) client adapter."""

from __future__ import annotations

import sys
from typing import Any

from .._core import (
    UsageTuple,
    _BaseClientProxy,
    _WrapConfig,
    invoke_async,
    invoke_sync,
    safe_request_model,
)
from .._event import extract_model, is_nonneg_int
from .._stream import make_stream_wrapper


def extract_mistral_usage(obj: Any) -> UsageTuple | None:
    """Extract (tokens_in, tokens_out, tokens_cached, None) via strict attribute whitelist."""
    if obj is None:
        return None
    usage = getattr(obj, "usage", None)
    if usage is None:
        return None

    prompt_tokens = getattr(usage, "prompt_tokens", None)
    completion_tokens = getattr(usage, "completion_tokens", None)
    if not is_nonneg_int(prompt_tokens) or not is_nonneg_int(completion_tokens):
        return None

    tokens_cached: int | None = None
    prompt_details = getattr(usage, "prompt_tokens_details", None)
    if prompt_details is not None:
        cached = getattr(prompt_details, "cached_tokens", None)
        if is_nonneg_int(cached):
            tokens_cached = cached
    if tokens_cached is None:
        flat_cached = getattr(usage, "cached_tokens", None)
        if is_nonneg_int(flat_cached):
            tokens_cached = flat_cached

    return prompt_tokens, completion_tokens, tokens_cached, None


def _unwrap_event(event: Any) -> Any:
    data = getattr(event, "data", None)
    return data if data is not None else event


def _extract_chunk_model(event: Any) -> str | None:
    return extract_model(_unwrap_event(event))


def _extract_chunk_usage(event: Any) -> UsageTuple | None:
    return extract_mistral_usage(_unwrap_event(event))


class _MistralChatProxy:
    def __init__(self, chat: Any, config: _WrapConfig) -> None:
        self._ashline_chat = chat
        self._ashline_config = config
        self._wrap_sync_stream = make_stream_wrapper(
            config,
            extract_usage=_extract_chunk_usage,
            extract_model=_extract_chunk_model,
            is_async=False,
        )
        self._wrap_async_stream = make_stream_wrapper(
            config,
            extract_usage=_extract_chunk_usage,
            extract_model=_extract_chunk_model,
            is_async=True,
        )

    def complete(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_chat.complete,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=False,
            extract_usage=extract_mistral_usage,
            extract_model=extract_model,
            missing_usage_msg="ashline: mistral response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect mistral response",
            request_metadata=kwargs,
        )

    def stream(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_chat.stream,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=True,
            extract_usage=extract_mistral_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_sync_stream,
            request_metadata=kwargs,
        )

    async def complete_async(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_chat.complete_async,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=False,
            extract_usage=extract_mistral_usage,
            extract_model=extract_model,
            missing_usage_msg="ashline: mistral response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect mistral response",
            request_metadata=kwargs,
        )

    async def stream_async(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_chat.stream_async,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=True,
            extract_usage=extract_mistral_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_async_stream,
            request_metadata=kwargs,
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_chat, name)


class _MistralClientProxy(_BaseClientProxy):
    def __init__(self, client: Any, config: _WrapConfig, is_async: bool) -> None:
        super().__init__(client, config, is_async)
        self._ashline_chat_proxy: _MistralChatProxy | None = None

    @property
    def chat(self) -> _MistralChatProxy:
        if self._ashline_chat_proxy is None:
            self._ashline_chat_proxy = _MistralChatProxy(
                self._ashline_client.chat,
                self._ashline_config,
            )
        return self._ashline_chat_proxy


class MistralAdapter:
    """Adapter detecting and wrapping ``mistralai.Mistral``."""

    def detect(self, client: Any) -> tuple[str, bool] | None:
        for mod_name in ("mistralai", "mistralai.sdk"):
            mod = sys.modules.get(mod_name)
            if mod is not None:
                client_cls = getattr(mod, "Mistral", None)
                if isinstance(client_cls, type) and isinstance(client, client_cls):
                    return "mistral", False
        return None

    def wrap(self, client: Any, config: _WrapConfig, is_async: bool) -> Any:
        return _MistralClientProxy(client, config, is_async=False)
