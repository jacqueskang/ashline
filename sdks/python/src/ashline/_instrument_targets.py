"""Per-provider resource-class instrumentation targets for ``ashline.instrument()``."""

from __future__ import annotations

from collections.abc import Callable
from typing import Any

from ._core import _WrapConfig
from ._event import extract_model, normalize_provider
from ._instrument import (
    _always_stream,
    _import_optional_module,
    _patch_method,
    _patch_stream_manager,
    _stream_kwarg,
)
from ._providers._anthropic_stream import _AnthropicStreamState, extract_anthropic_usage
from ._providers._google import (
    _safe_google_request_model,
    extract_google_genai_model,
    extract_google_genai_usage,
    extract_google_reasoning_tokens,
)
from ._providers._mistral import _extract_chunk_model as _extract_mistral_chunk_model
from ._providers._mistral import _extract_chunk_usage as _extract_mistral_chunk_usage
from ._providers._mistral import extract_mistral_usage
from ._providers._openai import (
    _extract_responses_chunk_model,
    _extract_responses_chunk_reasoning_tokens,
    _extract_responses_chunk_usage,
    extract_chat_reasoning_tokens,
    extract_chat_usage,
    extract_responses_reasoning_tokens,
    extract_responses_usage,
)
from ._stream_manager import open_stream_manager
from ._wrap import _infer_provider_from_base_url


def _resolve_openai_config(resource_self: Any, base_config: _WrapConfig) -> _WrapConfig:
    try:
        client = getattr(resource_self, "_client", None)
        if client is None:
            return base_config
        inferred = _infer_provider_from_base_url(client)
        if inferred is None:
            return base_config
        normalized = normalize_provider(inferred)
        if normalized == base_config.provider:
            return base_config
        return _WrapConfig(
            app_id=base_config.app_id,
            env=base_config.env,
            team=base_config.team,
            provider=normalized,
            exporter=base_config.exporter,
            sdk_provider="openai",
            is_instrument=True,
        )
    except Exception:
        return base_config


def _instrument_openai() -> bool:
    patched = False
    chat_mod = _import_optional_module("openai.resources.chat.completions")
    if chat_mod is not None:
        for cls_name, is_async in (("Completions", False), ("AsyncCompletions", True)):
            cls = getattr(chat_mod, cls_name, None)
            for method_name, is_stream_fn in (("create", _stream_kwarg), ("parse", None)):
                if _patch_method(
                    cls,
                    method_name,
                    "openai",
                    is_async=is_async,
                    extract_usage=extract_chat_usage,
                    extract_model_fn=extract_model,
                    reasoning_extractor=extract_chat_reasoning_tokens,
                    is_stream_fn=is_stream_fn,
                    config_resolver=_resolve_openai_config,
                ):
                    patched = True

    beta_mod = _import_optional_module("openai.resources.beta.chat.completions")
    if beta_mod is not None:
        for cls_name, is_async in (("Completions", False), ("AsyncCompletions", True)):
            cls = getattr(beta_mod, cls_name, None)
            if _patch_method(
                cls,
                "parse",
                "openai",
                is_async=is_async,
                extract_usage=extract_chat_usage,
                extract_model_fn=extract_model,
                reasoning_extractor=extract_chat_reasoning_tokens,
                config_resolver=_resolve_openai_config,
            ):
                patched = True

    resp_mod = _import_optional_module(
        "openai.resources.responses",
        "openai.resources.responses.responses",
    )
    if resp_mod is not None:
        for cls_name, is_async in (("Responses", False), ("AsyncResponses", True)):
            cls = getattr(resp_mod, cls_name, None)
            for method_name, is_stream_fn in (("create", _stream_kwarg), ("parse", None)):
                if _patch_method(
                    cls,
                    method_name,
                    "openai",
                    is_async=is_async,
                    extract_usage=extract_responses_usage,
                    extract_model_fn=extract_model,
                    stream_extract_usage=_extract_responses_chunk_usage,
                    stream_extract_model=_extract_responses_chunk_model,
                    reasoning_extractor=extract_responses_reasoning_tokens,
                    stream_reasoning_extractor=_extract_responses_chunk_reasoning_tokens,
                    is_stream_fn=is_stream_fn,
                    config_resolver=_resolve_openai_config,
                ):
                    patched = True
            if _patch_stream_manager(
                cls,
                "stream",
                "openai",
                opener=lambda target, cfg, a, kw, ia: open_stream_manager(
                    target,
                    cfg,
                    a,
                    kw,
                    is_async=ia,
                    final_attr="get_final_response",
                    extract_usage=extract_responses_usage,
                    label="openai responses",
                    request_metadata=kw,
                    reasoning_extractor=extract_responses_reasoning_tokens,
                ),
                is_async=is_async,
                config_resolver=_resolve_openai_config,
            ):
                patched = True
    return patched


def _instrument_anthropic() -> bool:
    mod = _import_optional_module("anthropic.resources.messages")
    if mod is None:
        return False
    patched = False
    for cls_name, is_async in (("Messages", False), ("AsyncMessages", True)):
        cls = getattr(mod, cls_name, None)
        if _patch_method(
            cls,
            "create",
            "anthropic",
            is_async=is_async,
            extract_usage=extract_anthropic_usage,
            extract_model_fn=extract_model,
            is_stream_fn=_stream_kwarg,
            state_factory=_AnthropicStreamState,
        ):
            patched = True
        if _patch_stream_manager(
            cls,
            "stream",
            "anthropic",
            opener=lambda target, cfg, a, kw, ia: open_stream_manager(
                target,
                cfg,
                a,
                kw,
                is_async=ia,
                final_attr="get_final_message",
                extract_usage=extract_anthropic_usage,
                label="anthropic",
            ),
            is_async=is_async,
        ):
            patched = True
    return patched


def _instrument_google() -> bool:
    mod = _import_optional_module("google.genai.models")
    if mod is None:
        return False
    patched = False
    for cls_name, is_async in (("Models", False), ("AsyncModels", True)):
        cls = getattr(mod, cls_name, None)
        for method_name, is_stream_fn in (
            ("generate_content", None),
            ("generate_content_stream", _always_stream),
        ):
            if _patch_method(
                cls,
                method_name,
                "google",
                is_async=is_async,
                extract_usage=extract_google_genai_usage,
                extract_model_fn=extract_google_genai_model,
                reasoning_extractor=extract_google_reasoning_tokens,
                is_stream_fn=is_stream_fn,
                request_model_fn=_safe_google_request_model,
            ):
                patched = True
    return patched


def _instrument_mistral() -> bool:
    mod = _import_optional_module("mistralai.chat")
    if mod is None:
        return False
    patched = False
    cls = getattr(mod, "Chat", None)
    for method_name, is_async, is_stream in (
        ("complete", False, False),
        ("stream", False, True),
        ("complete_async", True, False),
        ("stream_async", True, True),
    ):
        if _patch_method(
            cls,
            method_name,
            "mistral",
            is_async=is_async,
            extract_usage=extract_mistral_usage,
            extract_model_fn=extract_model,
            stream_extract_usage=_extract_mistral_chunk_usage,
            stream_extract_model=_extract_mistral_chunk_model,
            is_stream_fn=_always_stream if is_stream else None,
        ):
            patched = True
    return patched


_INSTRUMENTERS: dict[str, Callable[[], bool]] = {
    "openai": _instrument_openai,
    "anthropic": _instrument_anthropic,
    "google": _instrument_google,
    "mistral": _instrument_mistral,
}
