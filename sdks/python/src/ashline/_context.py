"""contextvars-based attribution scope for Ashline."""

from __future__ import annotations

from collections.abc import Mapping
from contextvars import ContextVar, Token
from types import TracebackType

_current_context: ContextVar[dict[str, str] | None] = ContextVar(
    "ashline_context",
    default=None,
)


def get_current_context() -> Mapping[str, str]:
    """Return an immutable snapshot view of the active attribution context."""
    state = _current_context.get()
    return state if state is not None else {}


class _ContextManager:
    """Sync and async context manager with shallow merge and exact token reset."""

    __slots__ = ("_updates", "_tokens")

    def __init__(self, updates: dict[str, str]) -> None:
        self._updates = updates
        self._tokens: list[Token[dict[str, str] | None]] = []

    def __enter__(self) -> None:
        prev = _current_context.get()
        merged = dict(prev) if prev is not None else {}
        merged.update(self._updates)
        self._tokens.append(_current_context.set(merged))
        return None

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        if self._tokens:
            _current_context.reset(self._tokens.pop())
        return None

    async def __aenter__(self) -> None:
        return self.__enter__()

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        return self.__exit__(exc_type, exc, tb)


def context(
    *,
    feature: str | None = None,
    team: str | None = None,
    env: str | None = None,
    session_id: str | None = None,
    app_id: str | None = None,
) -> _ContextManager:
    """Enter a scoped attribution context for sync or async LLM calls.

    Non-``None`` fields override enclosing scopes; omitted or ``None`` fields
    inherit from enclosing scopes. Exiting restores the previous scope exactly.
    """
    updates: dict[str, str] = {}
    if feature is not None:
        updates["feature"] = feature
    if team is not None:
        updates["team"] = team
    if env is not None:
        updates["env"] = env
    if session_id is not None:
        updates["session_id"] = session_id
    if app_id is not None:
        updates["app_id"] = app_id
    return _ContextManager(updates)
