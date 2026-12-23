"""Provider adapter protocol and ordered registry."""

from __future__ import annotations

from typing import Any, Protocol

from .._core import _WrapConfig
from ._anthropic import AnthropicAdapter
from ._google import GoogleGenAIAdapter
from ._mistral import MistralAdapter
from ._openai import OpenAIAdapter


class ProviderAdapter(Protocol):
    def detect(self, client: Any) -> tuple[str, bool] | None: ...

    def wrap(self, client: Any, config: _WrapConfig, is_async: bool) -> Any: ...


ADAPTERS: tuple[ProviderAdapter, ...] = (
    OpenAIAdapter(),
    AnthropicAdapter(),
    GoogleGenAIAdapter(),
    MistralAdapter(),
)

__all__ = ["ADAPTERS", "ProviderAdapter"]
