"""Google GenAI (``google-genai``) client adapter."""

from __future__ import annotations

import sys
from types import TracebackType
from typing import Any

from .._core import (
    UsageTuple,
    _BaseClientProxy,
    _WrapConfig,
    invoke_async,
    invoke_sync,
    safe_request_model,
)
from .._event import clean_str, is_nonneg_int
from .._stream import make_stream_wrapper


def extract_google_genai_usage(obj: Any) -> UsageTuple | None:
    """Extract (tokens_in, tokens_out, tokens_cached, None) from a google-genai response/chunk."""
    if obj is None:
        return None
    usage = getattr(obj, "usage_metadata", None)
    if usage is None:
        return None

    prompt_tokens = getattr(usage, "prompt_token_count", None)
    if not is_nonneg_int(prompt_tokens):
        return None
    tool_prompt = getattr(usage, "tool_use_prompt_token_count", None)
    tokens_in = prompt_tokens + (tool_prompt if is_nonneg_int(tool_prompt) else 0)

    cand_tokens = getattr(usage, "candidates_token_count", None)
    thought_tokens = getattr(usage, "thoughts_token_count", None)
    if not is_nonneg_int(cand_tokens) and not is_nonneg_int(thought_tokens):
        return None
    tokens_out = (cand_tokens if is_nonneg_int(cand_tokens) else 0) + (
        thought_tokens if is_nonneg_int(thought_tokens) else 0
    )

    cached = getattr(usage, "cached_content_token_count", None)
    tokens_cached = cached if is_nonneg_int(cached) else None
    return tokens_in, tokens_out, tokens_cached, None


def extract_google_genai_model(obj: Any) -> str | None:
    """Extract model identifier from a google-genai response/chunk via whitelist."""
    if obj is None:
        return None
    return clean_str(getattr(obj, "model_version", None), 128) or clean_str(
        getattr(obj, "model", None), 128
    )


def extract_google_reasoning_tokens(obj: Any) -> int | None:
    usage = getattr(obj, "usage_metadata", None) if obj is not None else None
    value = getattr(usage, "thoughts_token_count", None) if usage is not None else None
    return value if is_nonneg_int(value) else None


def _safe_google_request_model(args: tuple[Any, ...], kwargs: dict[str, Any]) -> str | None:
    model = safe_request_model(kwargs)
    if model is not None:
        return model
    try:
        if args and isinstance(args[0], str) and args[0]:
            return args[0]
    except Exception:
        return None
    return None


class _SyncGoogleGenAIModelsProxy:
    def __init__(self, models: Any, config: _WrapConfig) -> None:
        self._ashline_models = models
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=extract_google_genai_usage,
            extract_model=extract_google_genai_model,
            is_async=False,
            reasoning_extractor=extract_google_reasoning_tokens,
        )

    def generate_content(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_models.generate_content,
            args,
            kwargs,
            request_model=_safe_google_request_model(args, kwargs),
            is_stream=False,
            extract_usage=extract_google_genai_usage,
            extract_model=extract_google_genai_model,
            missing_usage_msg="ashline: google-genai response missing usage_metadata; skipping",
            inspect_error_msg="ashline: failed to inspect google-genai response",
            reasoning_extractor=extract_google_reasoning_tokens,
            request_metadata=kwargs,
        )

    def generate_content_stream(self, *args: Any, **kwargs: Any) -> Any:
        return invoke_sync(
            self._ashline_config,
            self._ashline_models.generate_content_stream,
            args,
            kwargs,
            request_model=_safe_google_request_model(args, kwargs),
            is_stream=True,
            extract_usage=extract_google_genai_usage,
            extract_model=extract_google_genai_model,
            wrap_stream=self._wrap_stream,
            request_metadata=kwargs,
            reasoning_extractor=extract_google_reasoning_tokens,
        )

    def __getattr__(self, name: str) -> Any:
        return getattr(self._ashline_models, name)


class _AsyncGoogleGenAIModelsProxy:
    def __init__(self, models: Any, config: _WrapConfig) -> None:
        self._ashline_models = models
        self._ashline_config = config
        self._wrap_stream = make_stream_wrapper(
            config,
            extract_usage=extract_google_genai_usage,
            extract_model=extract_google_genai_model,
            is_async=True,
            reasoning_extractor=extract_google_reasoning_tokens,
        )

    async def generate_content(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_models.generate_content,
            args,
            kwargs,
            request_model=_safe_google_request_model(args, kwargs),
            is_stream=False,
            extract_usage=extract_google_genai_usage,
            extract_model=extract_google_genai_model,
            missing_usage_msg="ashline: google-genai response missing usage_metadata; skipping",
            inspect_error_msg="ashline: failed to inspect google-genai response",
            reasoning_extractor=extract_google_reasoning_tokens,
            request_metadata=kwargs,
        )

    async def generate_content_stream(self, *args: Any, **kwargs: Any) -> Any:
        return await invoke_async(
            self._ashline_config,
            self._ashline_models.generate_content_stream,
            args,
            kwargs,
            request_model=_safe_google_request_model(args, kwargs),
            is_stream=True,
            extract_usage=extract_google_genai_usage,
            extract_model=extract_google_genai_model,
            wrap_stream=self._wrap_stream,
            request_metadata=kwargs,
            reasoning_extractor=extract_google_reasoning_tokens,
        )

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


class GoogleGenAIAdapter:
    """Adapter detecting and wrapping ``google.genai.Client``."""

    def detect(self, client: Any) -> tuple[str, bool] | None:
        for mod_name in ("google.genai", "google.genai.client"):
            mod = sys.modules.get(mod_name)
            if mod is not None:
                client_cls = getattr(mod, "Client", None)
                if isinstance(client_cls, type) and isinstance(client, client_cls):
                    return "google", False
        return None

    def wrap(self, client: Any, config: _WrapConfig, is_async: bool) -> Any:
        return _GoogleGenAIClientProxy(client, config, is_async=False)
