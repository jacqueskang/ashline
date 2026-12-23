"""Anthropic usage normalization and stream-event state accumulator."""

from __future__ import annotations

import logging
from collections.abc import Mapping
from typing import Any

from .._core import UsageTuple, _WrapConfig, safe_emit_event, safe_emit_exception
from .._event import extract_model, is_nonneg_int

logger = logging.getLogger("ashline")


def extract_anthropic_usage_fields(
    usage: Any,
) -> tuple[int | None, int | None, int | None, int | None]:
    """Extract raw (input_tokens, output_tokens, cache_read, cache_write) from usage."""
    if usage is None:
        return None, None, None, None

    raw_in = getattr(usage, "input_tokens", None)
    raw_out = getattr(usage, "output_tokens", None)
    raw_cache_read = getattr(usage, "cache_read_input_tokens", None)
    raw_cache_write = getattr(usage, "cache_creation_input_tokens", None)

    uncached_in = raw_in if is_nonneg_int(raw_in) else None
    tokens_out = raw_out if is_nonneg_int(raw_out) else None
    cache_read = raw_cache_read if is_nonneg_int(raw_cache_read) else None
    cache_write = raw_cache_write if is_nonneg_int(raw_cache_write) else None
    return uncached_in, tokens_out, cache_read, cache_write


def normalize_anthropic_usage(
    uncached_in: int | None,
    output_tokens: int | None,
    cache_read: int | None,
    cache_write: int | None,
) -> UsageTuple | None:
    """Normalize Anthropic usage into schema (tokens_in, tokens_out, cached, cache_write)."""
    if uncached_in is None or output_tokens is None:
        return None
    tokens_in = uncached_in + (cache_read or 0) + (cache_write or 0)
    return tokens_in, output_tokens, cache_read, cache_write


def extract_anthropic_usage(obj: Any) -> UsageTuple | None:
    """Extract and normalize Anthropic usage from a Message object."""
    if obj is None:
        return None
    usage = getattr(obj, "usage", None)
    if usage is None:
        return None
    uncached_in, tokens_out, cache_read, cache_write = extract_anthropic_usage_fields(usage)
    return normalize_anthropic_usage(uncached_in, tokens_out, cache_read, cache_write)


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

    def _current_usage(self) -> UsageTuple | None:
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
        safe_emit_event(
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
        safe_emit_exception(
            self._config,
            ctx=self._ctx,
            start_ns=self._start_ns,
            model=self._model,
            is_stream=True,
            exc=exc,
            outcome_status=outcome_status,
            usage=self._current_usage(),
        )


def _emit_final_message(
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
    safe_emit_event(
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
