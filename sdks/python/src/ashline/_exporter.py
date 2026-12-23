"""Local fail-open exporters (file / stdout / no-op) for Ashline."""

from __future__ import annotations

import json
import logging
import os
import sys
import threading
from pathlib import Path
from typing import Any

DEFAULT_EXPORTER = "file"
DEFAULT_LOG_PATH = ".ashline/events.jsonl"

logger = logging.getLogger("ashline")

_STDOUT_LOCK = threading.Lock()
_PATH_LOCKS_GUARD = threading.Lock()
_PATH_LOCKS: dict[str, threading.Lock] = {}


def _get_path_lock(path: Path) -> threading.Lock:
    key = os.path.abspath(os.fspath(path))
    with _PATH_LOCKS_GUARD:
        lock = _PATH_LOCKS.get(key)
        if lock is None:
            lock = threading.Lock()
            _PATH_LOCKS[key] = lock
        return lock


def _serialize_event(event: dict[str, Any]) -> str:
    return json.dumps(event, separators=(",", ":"), ensure_ascii=False) + "\n"


class _BaseExporter:
    def emit(self, event: dict[str, Any]) -> None:  # pragma: no cover - abstract
        raise NotImplementedError


class _NoopExporter(_BaseExporter):
    def emit(self, event: dict[str, Any]) -> None:
        return None


class _StdoutExporter(_BaseExporter):
    def emit(self, event: dict[str, Any]) -> None:
        line = _serialize_event(event)
        with _STDOUT_LOCK:
            stream = sys.stdout
            if stream is None:
                return
            stream.write(line)
            stream.flush()


class _FileExporter(_BaseExporter):
    def __init__(self, path: Path) -> None:
        self._path = path
        self._lock = _get_path_lock(path)

    def emit(self, event: dict[str, Any]) -> None:
        payload = _serialize_event(event).encode("utf-8")
        with self._lock:
            self._path.parent.mkdir(parents=True, exist_ok=True)
            with open(self._path, "ab") as fh:
                fh.write(payload)


def build_exporter(
    exporter: str | None = None,
    log_path: str | os.PathLike[str] | None = None,
) -> _BaseExporter:
    """Resolve and construct a local exporter with fail-open fallback."""
    if exporter is not None:
        selected = exporter
    else:
        env_exporter = os.environ.get("ASHLINE_EXPORTER")
        selected = env_exporter if env_exporter else DEFAULT_EXPORTER

    if selected == "file":
        if log_path is not None:
            resolved_path = Path(log_path)
        else:
            env_log_path = os.environ.get("ASHLINE_LOG_PATH")
            resolved_path = Path(env_log_path if env_log_path else DEFAULT_LOG_PATH)
        return _FileExporter(resolved_path)

    if selected == "stdout":
        return _StdoutExporter()

    logger.warning(
        "ashline: invalid exporter %r (expected 'file' or 'stdout'); disabling export",
        selected,
    )
    return _NoopExporter()
