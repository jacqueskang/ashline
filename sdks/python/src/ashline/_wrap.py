"""Public ``ashline.wrap()`` entrypoint and ``base_url`` provider inference."""

from __future__ import annotations

import logging
import os
from typing import Any, TypeVar
from urllib.parse import urlparse

from ._core import _WrapConfig
from ._event import normalize_provider
from ._exporter import ExporterArg, build_exporter
from ._providers import ADAPTERS, ProviderAdapter

logger = logging.getLogger("ashline")

T = TypeVar("T")

_BASE_URL_PROVIDER_HOSTS: tuple[tuple[str, str], ...] = (
    ("openai.com", "openai"),
    ("anthropic.com", "anthropic"),
    ("mistral.ai", "mistral"),
    ("deepseek.com", "deepseek"),
    ("moonshot.ai", "moonshotai"),
    ("moonshot.cn", "moonshotai"),
    ("x.ai", "xai"),
    ("generativelanguage.googleapis.com", "google"),
    ("aiplatform.googleapis.com", "google"),
    ("openrouter.ai", "openrouter"),
    ("deepinfra.com", "deepinfra"),
    ("openai.azure.com", "azure"),
    ("services.ai.azure.com", "azure"),
    ("models.ai.azure.com", "azure"),
    ("cognitiveservices.azure.com", "azure"),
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


def _detect_adapter(client: Any) -> tuple[ProviderAdapter, str, bool]:
    for adapter in ADAPTERS:
        matched = adapter.detect(client)
        if matched is not None:
            provider_kind, is_async = matched
            return adapter, provider_kind, is_async
    raise TypeError(
        "ashline.wrap() only supports openai.OpenAI, openai.AsyncOpenAI, "
        "anthropic.Anthropic, anthropic.AsyncAnthropic, google.genai.Client, "
        f"and mistralai.Mistral clients; got {type(client).__name__}"
    )


def wrap(
    client: T,
    *,
    app_id: str | None = None,
    env: str | None = None,
    team: str | None = None,
    provider: str | None = None,
    exporter: ExporterArg = None,
    log_path: str | os.PathLike[str] | None = None,
) -> T:
    """Wrap an official LLM SDK client for metadata-only usage tracking.

    Supports ``openai.OpenAI``, ``openai.AsyncOpenAI``, ``anthropic.Anthropic``,
    ``anthropic.AsyncAnthropic``, ``google.genai.Client``, and
    ``mistralai.Mistral``. Automatically infers ``provider`` from
    ``client.base_url`` for known OpenAI-compatible hosts (such as Mistral,
    DeepSeek, xAI, Google Gemini, and OpenRouter) unless ``provider`` is
    explicitly passed. ``exporter`` accepts ``"file"`` (default), ``"stdout"``,
    ``"stderr"``, ``"otel"`` (soft-imports host ``opentelemetry-api``), or a
    custom callable ``(event_dict) -> None`` (or object with ``.emit(event)``).
    Returns a lightweight proxy object that delegates all attributes and
    request parameters unchanged, emitting metadata-only events conforming to
    ``schema/event.v1.json``.
    """
    adapter, provider_kind, is_async = _detect_adapter(client)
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
        sdk_provider=provider_kind,
    )
    return adapter.wrap(client, config, is_async=is_async)  # type: ignore[no-any-return]
