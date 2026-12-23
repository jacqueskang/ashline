"""Local fail-open exporters (file / daily-rotated file / stdout / no-op) for Ashline."""

from __future__ import annotations

import json
import logging
import os
import re
import sys
import threading
from datetime import date, datetime, timedelta, timezone
from pathlib import Path
from typing import Any

DEFAULT_EXPORTER = "file"
DEFAULT_LOG_DIR = ".ashline"
DEFAULT_FILE_STEM = "events"
DEFAULT_FILE_SUFFIX = ".jsonl"
DEFAULT_LOG_PATH = f"{DEFAULT_LOG_DIR}/{DEFAULT_FILE_STEM}{DEFAULT_FILE_SUFFIX}"

logger = logging.getLogger("ashline")

_STDOUT_LOCK = threading.Lock()
_PATH_LOCKS_GUARD = threading.Lock()
_PATH_LOCKS: dict[str, threading.Lock] = {}


def _utc_today() -> date:
    return datetime.now(timezone.utc).date()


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


def _parse_retention_days() -> int | None:
    raw = os.environ.get("ASHLINE_RETENTION_DAYS")
    if raw is None or not raw.strip():
        return None
    stripped = raw.strip()
    try:
        days = int(stripped)
    except ValueError:
        logger.warning(
            "ashline: invalid ASHLINE_RETENTION_DAYS=%r (expected positive integer); disabling",
            raw,
        )
        return None
    if days < 1:
        logger.warning(
            "ashline: invalid ASHLINE_RETENTION_DAYS=%r (must be >= 1); disabling",
            raw,
        )
        return None
    return days


def _parse_rotate_mode() -> str:
    raw = os.environ.get("ASHLINE_ROTATE")
    if raw is None or not raw.strip():
        return ""
    mode = raw.strip().lower()
    if mode in ("daily", "none"):
        return mode
    logger.warning(
        "ashline: invalid ASHLINE_ROTATE=%r (expected 'daily' or 'none'); using default",
        raw,
    )
    return ""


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


class _DailyFileExporter(_BaseExporter):
    """Append-only UTC daily rotated JSONL writer with optional opt-in retention pruning."""

    def __init__(
        self,
        directory: Path,
        stem: str,
        suffix: str,
        retention_days: int | None = None,
    ) -> None:
        self._directory = directory
        self._stem = stem
        self._suffix = suffix
        self._retention_days = retention_days
        self._last_pruned_day: date | None = None
        self._prune_lock = threading.Lock()
        self._name_re = re.compile(
            rf"^{re.escape(stem)}-(\d{{4}}-\d{{2}}-\d{{2}}){re.escape(suffix)}$"
        )

    def _target_for_day(self, day: date) -> Path:
        return self._directory / f"{self._stem}-{day.isoformat()}{self._suffix}"

    def _prune_expired(self, today: date) -> None:
        if self._retention_days is None:
            return
        cutoff = today - timedelta(days=self._retention_days - 1)
        try:
            if not self._directory.is_dir():
                return
            for entry in self._directory.iterdir():
                if not entry.is_file():
                    continue
                match = self._name_re.match(entry.name)
                if match is None:
                    continue
                try:
                    file_day = date.fromisoformat(match.group(1))
                except ValueError:
                    continue
                if file_day < cutoff:
                    try:
                        entry.unlink(missing_ok=True)
                    except OSError:
                        logger.debug("ashline: failed to prune %s", entry, exc_info=True)
        except Exception:
            logger.debug("ashline: failed to prune expired log files", exc_info=True)

    def emit(self, event: dict[str, Any]) -> None:
        today = _utc_today()
        target = self._target_for_day(today)
        payload = _serialize_event(event).encode("utf-8")
        with _get_path_lock(target):
            self._directory.mkdir(parents=True, exist_ok=True)
            with open(target, "ab") as fh:
                fh.write(payload)

        if self._retention_days is not None and self._last_pruned_day != today:
            with self._prune_lock:
                if self._last_pruned_day != today:
                    self._last_pruned_day = today
                    self._prune_expired(today)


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

    if selected == "stdout":
        return _StdoutExporter()

    if selected != "file":
        logger.warning(
            "ashline: invalid exporter %r (expected 'file' or 'stdout'); disabling export",
            selected,
        )
        return _NoopExporter()

    rotate_mode = _parse_rotate_mode()
    retention_days = _parse_retention_days()

    raw_path: str | os.PathLike[str] | None = log_path
    if raw_path is None:
        env_log_path = os.environ.get("ASHLINE_LOG_PATH")
        if env_log_path:
            raw_path = env_log_path

    if raw_path is None:
        if rotate_mode == "none":
            return _FileExporter(Path(DEFAULT_LOG_PATH))
        return _DailyFileExporter(
            Path(DEFAULT_LOG_DIR), DEFAULT_FILE_STEM, DEFAULT_FILE_SUFFIX, retention_days
        )

    path_str = os.fspath(raw_path)
    resolved = Path(raw_path)
    is_dir_target = resolved.is_dir() or path_str.endswith(("/", os.sep))
    if is_dir_target:
        if rotate_mode == "none":
            return _FileExporter(resolved / f"{DEFAULT_FILE_STEM}{DEFAULT_FILE_SUFFIX}")
        return _DailyFileExporter(resolved, DEFAULT_FILE_STEM, DEFAULT_FILE_SUFFIX, retention_days)

    if rotate_mode == "daily":
        stem = resolved.stem or DEFAULT_FILE_STEM
        suffix = resolved.suffix or DEFAULT_FILE_SUFFIX
        return _DailyFileExporter(resolved.parent, stem, suffix, retention_days)

    return _FileExporter(resolved)
