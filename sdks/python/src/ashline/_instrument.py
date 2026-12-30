"""Explicit, idempotent, and reversible class-method instrumentation for Ashline."""

from __future__ import annotations

import functools
import importlib
import logging
import os
import threading
from collections.abc import Callable, Mapping
from typing import Any

from ._core import (
    ModelExtractor,
    UsageExtractor,
    _WrapConfig,
    invoke_async,
    invoke_sync,
    safe_request_model,
)
from ._exporter import ExporterArg, build_exporter
from ._stream import _StreamObserver, make_stream_wrapper

logger = logging.getLogger("ashline")

SUPPORTED_PROVIDERS: tuple[str, ...] = ("openai", "anthropic", "google", "mistral")

_PATCH_LOCK = threading.Lock()
_ORIGINALS: dict[tuple[type[Any], str], tuple[str, Any, bool]] = {}
_ACTIVE_CONFIGS: dict[str, _WrapConfig] = {}

ConfigResolver = Callable[[Any, _WrapConfig], _WrapConfig]
RequestModelFn = Callable[[tuple[Any, ...], dict[str, Any]], str | None]
IsStreamFn = Callable[[dict[str, Any]], bool]


def get_instrument_defaults(provider: str) -> tuple[str | None, str | None, str | None]:
    """Return active ``instrument()`` defaults ``(app_id, env, team)`` for a provider."""
    cfg = _ACTIVE_CONFIGS.get(provider)
    if cfg is None:
        return None, None, None
    return cfg.app_id, cfg.env, cfg.team


def _import_optional_module(*module_names: str) -> Any | None:
    for name in module_names:
        try:
            return importlib.import_module(name)
        except ImportError:
            continue
        except Exception:
            logger.debug("ashline: failed to import %s for instrumentation", name, exc_info=True)
            return None
    return None


def _patch_attr(cls: type[Any], method_name: str, provider_name: str, wrapper: Any) -> bool:
    key = (cls, method_name)
    if key in _ORIGINALS:
        return False
    existed_in_dict = method_name in cls.__dict__
    original = cls.__dict__[method_name] if existed_in_dict else getattr(cls, method_name)
    _ORIGINALS[key] = (provider_name, original, existed_in_dict)
    setattr(cls, method_name, wrapper)
    return True


def _prepare_call(
    self_obj: Any,
    args: tuple[Any, ...],
    kwargs: dict[str, Any],
    *,
    provider_name: str,
    is_stream_fn: IsStreamFn | None,
    request_model_fn: RequestModelFn | None,
    config_resolver: ConfigResolver | None,
) -> tuple[_WrapConfig, bool, str | None] | None:
    base_cfg = _ACTIVE_CONFIGS.get(provider_name)
    if base_cfg is None:
        return None
    cfg = config_resolver(self_obj, base_cfg) if config_resolver is not None else base_cfg
    is_stream = is_stream_fn(kwargs) if is_stream_fn is not None else False
    req_model = (
        request_model_fn(args, kwargs)
        if request_model_fn is not None
        else safe_request_model(kwargs)
    )
    return cfg, is_stream, req_model


def _make_sync_wrapper(
    original: Callable[..., Any],
    *,
    provider_name: str,
    extract_usage: UsageExtractor,
    extract_model_fn: ModelExtractor,
    stream_extract_usage: UsageExtractor | None = None,
    stream_extract_model: ModelExtractor | None = None,
    reasoning_extractor: Callable[[Any], int | None] | None = None,
    stream_reasoning_extractor: Callable[[Any], int | None] | None = None,
    is_stream_fn: IsStreamFn | None = None,
    request_model_fn: RequestModelFn | None = None,
    config_resolver: ConfigResolver | None = None,
    state_factory: Callable[[_WrapConfig, Mapping[str, str], int, str | None], _StreamObserver]
    | None = None,
) -> Callable[..., Any]:
    @functools.wraps(original)
    def wrapper(self: Any, *args: Any, **kwargs: Any) -> Any:
        try:
            prepared = _prepare_call(
                self,
                args,
                kwargs,
                provider_name=provider_name,
                is_stream_fn=is_stream_fn,
                request_model_fn=request_model_fn,
                config_resolver=config_resolver,
            )
        except Exception:
            logger.debug("ashline: failed to prepare instrumented sync call", exc_info=True)
            prepared = None
        if prepared is None:
            return original(self, *args, **kwargs)
        cfg, is_stream, req_model = prepared
        wrap_stream = (
            make_stream_wrapper(
                cfg,
                extract_usage=stream_extract_usage or extract_usage,
                extract_model=stream_extract_model or extract_model_fn,
                is_async=False,
                state_factory=state_factory,
                reasoning_extractor=stream_reasoning_extractor or reasoning_extractor,
            )
            if is_stream
            else None
        )
        return invoke_sync(
            cfg,
            original,
            (self, *args),
            kwargs,
            request_model=req_model,
            is_stream=is_stream,
            extract_usage=extract_usage,
            extract_model=extract_model_fn,
            wrap_stream=wrap_stream,
            reasoning_extractor=reasoning_extractor,
        )

    return wrapper


def _make_async_wrapper(
    original: Callable[..., Any],
    *,
    provider_name: str,
    extract_usage: UsageExtractor,
    extract_model_fn: ModelExtractor,
    stream_extract_usage: UsageExtractor | None = None,
    stream_extract_model: ModelExtractor | None = None,
    reasoning_extractor: Callable[[Any], int | None] | None = None,
    stream_reasoning_extractor: Callable[[Any], int | None] | None = None,
    is_stream_fn: IsStreamFn | None = None,
    request_model_fn: RequestModelFn | None = None,
    config_resolver: ConfigResolver | None = None,
    state_factory: Callable[[_WrapConfig, Mapping[str, str], int, str | None], _StreamObserver]
    | None = None,
) -> Callable[..., Any]:
    @functools.wraps(original)
    async def wrapper(self: Any, *args: Any, **kwargs: Any) -> Any:
        try:
            prepared = _prepare_call(
                self,
                args,
                kwargs,
                provider_name=provider_name,
                is_stream_fn=is_stream_fn,
                request_model_fn=request_model_fn,
                config_resolver=config_resolver,
            )
        except Exception:
            logger.debug("ashline: failed to prepare instrumented async call", exc_info=True)
            prepared = None
        if prepared is None:
            return await original(self, *args, **kwargs)
        cfg, is_stream, req_model = prepared
        wrap_stream = (
            make_stream_wrapper(
                cfg,
                extract_usage=stream_extract_usage or extract_usage,
                extract_model=stream_extract_model or extract_model_fn,
                is_async=True,
                state_factory=state_factory,
                reasoning_extractor=stream_reasoning_extractor or reasoning_extractor,
            )
            if is_stream
            else None
        )
        return await invoke_async(
            cfg,
            original,
            (self, *args),
            kwargs,
            request_model=req_model,
            is_stream=is_stream,
            extract_usage=extract_usage,
            extract_model=extract_model_fn,
            wrap_stream=wrap_stream,
            reasoning_extractor=reasoning_extractor,
        )

    return wrapper


def _patch_method(
    cls: type[Any] | None,
    method_name: str,
    provider_name: str,
    *,
    is_async: bool,
    **kwargs: Any,
) -> bool:
    if cls is None or not hasattr(cls, method_name):
        return False
    if (cls, method_name) in _ORIGINALS:
        return True
    original = getattr(cls, method_name)
    if not callable(original):
        return False
    factory = _make_async_wrapper if is_async else _make_sync_wrapper
    wrapper = factory(original, provider_name=provider_name, **kwargs)
    return _patch_attr(cls, method_name, provider_name, wrapper)


def _patch_stream_manager(
    cls: type[Any] | None,
    method_name: str,
    provider_name: str,
    *,
    opener: Callable[[Any, _WrapConfig, tuple[Any, ...], dict[str, Any], bool], Any],
    is_async: bool,
    config_resolver: ConfigResolver | None = None,
) -> bool:
    if cls is None or not hasattr(cls, method_name):
        return False
    if (cls, method_name) in _ORIGINALS:
        return True
    original = getattr(cls, method_name)
    if not callable(original):
        return False

    class _BoundStreamTarget:
        __slots__ = ("_self",)

        def __init__(self, self_obj: Any) -> None:
            self._self = self_obj

        def stream(self, *args: Any, **kwargs: Any) -> Any:
            return original(self._self, *args, **kwargs)

    @functools.wraps(original)
    def wrapper(self: Any, *args: Any, **kwargs: Any) -> Any:
        base_cfg = _ACTIVE_CONFIGS.get(provider_name)
        if base_cfg is None:
            return original(self, *args, **kwargs)
        cfg = base_cfg
        if config_resolver is not None:
            try:
                cfg = config_resolver(self, base_cfg)
            except Exception:
                logger.debug("ashline: failed to resolve stream manager config", exc_info=True)
                cfg = base_cfg
        return opener(_BoundStreamTarget(self), cfg, args, kwargs, is_async)

    return _patch_attr(cls, method_name, provider_name, wrapper)


def _stream_kwarg(kwargs: dict[str, Any]) -> bool:
    return kwargs.get("stream") is True


def _always_stream(_kwargs: dict[str, Any]) -> bool:
    return True


def _normalize_targets(providers: tuple[str, ...]) -> list[str]:
    if not providers:
        return list(SUPPORTED_PROVIDERS)
    seen: list[str] = []
    for raw in providers:
        name = raw.strip().lower()
        if not name:
            continue
        if name not in SUPPORTED_PROVIDERS:
            logger.warning(
                "ashline: unsupported instrument provider %r (expected one of %s); skipping",
                raw,
                ", ".join(SUPPORTED_PROVIDERS),
            )
            continue
        if name not in seen:
            seen.append(name)
    return seen


def instrument(
    *providers: str,
    app_id: str | None = None,
    env: str | None = None,
    team: str | None = None,
    exporter: ExporterArg = None,
    log_path: str | os.PathLike[str] | None = None,
) -> list[str]:
    """Explicitly instrument installed official LLM SDK resource classes.

    Idempotent and reversible via ``ashline.uninstrument()``. Never patches
    ``httpx``/``urllib3`` transport layers and never mutates request arguments.
    Returns the list of providers that are actively instrumented.
    """
    from ._instrument_targets import _INSTRUMENTERS

    targets = _normalize_targets(providers)
    resolved_exporter = build_exporter(exporter=exporter, log_path=log_path)
    active: list[str] = []

    with _PATCH_LOCK:
        for provider_name in targets:
            cfg = _WrapConfig(
                app_id=app_id,
                env=env,
                team=team,
                provider=provider_name,
                exporter=resolved_exporter,
                sdk_provider=provider_name,
                is_instrument=True,
            )
            _ACTIVE_CONFIGS[provider_name] = cfg
            try:
                ok = _INSTRUMENTERS[provider_name]()
            except Exception:
                logger.debug(
                    "ashline: failed to instrument provider %s", provider_name, exc_info=True
                )
                ok = False
            if ok or any(p == provider_name for p, _, _ in _ORIGINALS.values()):
                active.append(provider_name)
            else:
                _ACTIVE_CONFIGS.pop(provider_name, None)
    return active


def uninstrument(*providers: str) -> list[str]:
    """Restore original SDK class methods patched by ``ashline.instrument()``.

    With no arguments, restores every instrumented provider. Returns the list
    of providers that were actually restored.
    """
    with _PATCH_LOCK:
        if not providers:
            targets = list(
                dict.fromkeys([*_ACTIVE_CONFIGS.keys(), *(p for p, _, _ in _ORIGINALS.values())])
            )
        else:
            targets = _normalize_targets(providers)

        target_set = set(targets)
        restored_set: set[str] = set()

        for key in list(_ORIGINALS.keys()):
            cls, method_name = key
            provider_name, original, existed_in_dict = _ORIGINALS[key]
            if provider_name not in target_set:
                continue
            try:
                if existed_in_dict:
                    setattr(cls, method_name, original)
                else:
                    delattr(cls, method_name)
            except Exception:
                logger.debug(
                    "ashline: failed to restore %s.%s", cls.__name__, method_name, exc_info=True
                )
            _ORIGINALS.pop(key, None)
            restored_set.add(provider_name)

        for provider_name in target_set:
            if _ACTIVE_CONFIGS.pop(provider_name, None) is not None:
                restored_set.add(provider_name)

        return [p for p in targets if p in restored_set]
