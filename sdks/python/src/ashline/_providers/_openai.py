"""OpenAI client adapter (chat.completions & responses)."""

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
from .._stream_manager import open_stream_manager


def extract_chat_usage(obj: Any) -> UsageTuple | None:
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

    return prompt_tokens, completion_tokens, tokens_cached, None


def _reasoning_details(usage: Any, *names: str) -> int | None:
    for name in names:
        details = getattr(usage, name, None)
        value = getattr(details, "reasoning_tokens", None) if details is not None else None
        if is_nonneg_int(value):
            return value
    return None


def extract_chat_reasoning_tokens(obj: Any) -> int | None:
    usage = getattr(obj, "usage", None) if obj is not None else None
    return _reasoning_details(usage, "completion_tokens_details") if usage is not None else None


def extract_responses_reasoning_tokens(obj: Any) -> int | None:
    usage = getattr(obj, "usage", None) if obj is not None else None
    return _reasoning_details(usage, "output_tokens_details") if usage is not None else None


def extract_chat_chunk_reasoning_tokens(chunk: Any) -> int | None:
    return extract_chat_reasoning_tokens(chunk)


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


def _extract_responses_chunk_model(chunk: Any) -> str | None:
    return extract_model(getattr(chunk, "response", None))


def _extract_responses_chunk_usage(chunk: Any) -> UsageTuple | None:
    return extract_responses_usage(getattr(chunk, "response", None))


def _extract_responses_chunk_reasoning_tokens(chunk: Any) -> int | None:
    return extract_responses_reasoning_tokens(getattr(chunk, "response", None))


class _SyncCompletionsProxy:
    def __init__(self, completions: Any, config: _WrapConfig) -> None:
        self._ashline_completions = completions
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=extract_chat_usage,
            extract_model=extract_model,
            is_async=False,
            reasoning_extractor=extract_chat_reasoning_tokens,
        )

    def create(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_completions.create,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=kwargs.get("stream") is True,
            extract_usage=extract_chat_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: completion response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect completion response",
            reasoning_extractor=extract_chat_reasoning_tokens,
            request_metadata=kwargs,
        )

    def parse(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_completions.parse,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=False,
            extract_usage=extract_chat_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: completion parse response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect completion parse response",
            reasoning_extractor=extract_chat_reasoning_tokens,
            request_metadata=kwargs,
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_completions, name)


class _AsyncCompletionsProxy:
    def __init__(self, completions: Any, config: _WrapConfig) -> None:
        self._ashline_completions = completions
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=extract_chat_usage,
            extract_model=extract_model,
            is_async=True,
            reasoning_extractor=extract_chat_reasoning_tokens,
        )

    async def create(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_completions.create,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=kwargs.get("stream") is True,
            extract_usage=extract_chat_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: completion response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect completion response",
            reasoning_extractor=extract_chat_reasoning_tokens,
            request_metadata=kwargs,
        )

    async def parse(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_completions.parse,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=False,
            extract_usage=extract_chat_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: completion parse response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect completion parse response",
            reasoning_extractor=extract_chat_reasoning_tokens,
            request_metadata=kwargs,
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_completions, name)


class _SyncResponsesProxy:
    def __init__(self, responses: Any, config: _WrapConfig) -> None:
        self._ashline_responses = responses
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=_extract_responses_chunk_usage,
            extract_model=_extract_responses_chunk_model,
            is_async=False,
            reasoning_extractor=_extract_responses_chunk_reasoning_tokens,
        )

    def create(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_responses.create,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=kwargs.get("stream") is True,
            extract_usage=extract_responses_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: responses API response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect responses API response",
            reasoning_extractor=extract_responses_reasoning_tokens,
            request_metadata=kwargs,
        )

    def parse(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_responses.parse,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=False,
            extract_usage=extract_responses_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: responses parse response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect responses parse response",
            reasoning_extractor=extract_responses_reasoning_tokens,
            request_metadata=kwargs,
        )

    def stream(self, *args: Any, **kwargs: Any) -> Any:
        return open_stream_manager(
            self._ashline_responses,
            self._ashline_config,
            args,
            kwargs,
            is_async=False,
            final_attr="get_final_response",
            extract_usage=extract_responses_usage,
            request_metadata=kwargs,
            reasoning_extractor=extract_responses_reasoning_tokens,
            label="openai responses",
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_responses, name)


class _AsyncResponsesProxy:
    def __init__(self, responses: Any, config: _WrapConfig) -> None:
        self._ashline_responses = responses
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=_extract_responses_chunk_usage,
            extract_model=_extract_responses_chunk_model,
            is_async=True,
            reasoning_extractor=_extract_responses_chunk_reasoning_tokens,
        )

    async def create(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_responses.create,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=kwargs.get("stream") is True,
            extract_usage=extract_responses_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: responses API response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect responses API response",
            reasoning_extractor=extract_responses_reasoning_tokens,
            request_metadata=kwargs,
        )

    async def parse(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_responses.parse,
            args,
            kwargs,
            request_model=safe_request_model(kwargs),
            is_stream=False,
            extract_usage=extract_responses_usage,
            extract_model=extract_model,
            wrap_stream=self._wrap_stream,
            missing_usage_msg="ashline: responses parse response missing usage; skipping event",
            inspect_error_msg="ashline: failed to inspect responses parse response",
            reasoning_extractor=extract_responses_reasoning_tokens,
            request_metadata=kwargs,
        )

    def stream(self, *args: Any, **kwargs: Any) -> Any:
        return open_stream_manager(
            self._ashline_responses,
            self._ashline_config,
            args,
            kwargs,
            is_async=True,
            final_attr="get_final_response",
            extract_usage=extract_responses_usage,
            label="openai responses",
            request_metadata=kwargs,
            reasoning_extractor=extract_responses_reasoning_tokens,
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_responses, name)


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


class _BetaProxy:
    def __init__(self, beta: Any, config: _WrapConfig, is_async: bool) -> None:
        self._ashline_beta = beta
        self._ashline_config = config
        self._ashline_is_async = is_async
        self._ashline_chat_proxy: _ChatProxy | None = None

    @property
    def chat(self) -> _ChatProxy:
        if self._ashline_chat_proxy is None:
            self._ashline_chat_proxy = _ChatProxy(
                self._ashline_beta.chat,
                self._ashline_config,
                self._ashline_is_async,
            )
        return self._ashline_chat_proxy

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_beta, name)


class _OpenAIClientProxy(_BaseClientProxy):
    def __init__(self, client: Any, config: _WrapConfig, is_async: bool) -> None:
        super().__init__(client, config, is_async)
        self._ashline_chat_proxy: _ChatProxy | None = None
        self._ashline_beta_proxy: _BetaProxy | None = None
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
    def beta(self) -> _BetaProxy:
        if self._ashline_beta_proxy is None:
            self._ashline_beta_proxy = _BetaProxy(
                self._ashline_client.beta,
                self._ashline_config,
                self._ashline_is_async,
            )
        return self._ashline_beta_proxy

    @property
    def responses(self) -> Any:
        if self._ashline_responses_proxy is None:
            raw = self._ashline_client.responses
            if self._ashline_is_async:
                self._ashline_responses_proxy = _AsyncResponsesProxy(raw, self._ashline_config)
            else:
                self._ashline_responses_proxy = _SyncResponsesProxy(raw, self._ashline_config)
        return self._ashline_responses_proxy


class OpenAIAdapter:
    """Adapter detecting and wrapping ``openai.OpenAI`` / ``openai.AsyncOpenAI``."""

    def detect(self, client: Any) -> tuple[str, bool] | None:
        mod = sys.modules.get("openai")
        if mod is None:
            return None
        async_cls = getattr(mod, "AsyncOpenAI", None)
        if isinstance(async_cls, type) and isinstance(client, async_cls):
            return "openai", True
        sync_cls = getattr(mod, "OpenAI", None)
        if isinstance(sync_cls, type) and isinstance(client, sync_cls):
            return "openai", False
        return None

    def wrap(self, client: Any, config: _WrapConfig, is_async: bool) -> Any:
        return _OpenAIClientProxy(client, config, is_async=is_async)
