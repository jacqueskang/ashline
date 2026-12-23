"""Shared test helpers, schema validator, and contract assertions for Ashline Python tests."""

from __future__ import annotations

import asyncio
import json
import os
import tempfile
import types
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

from jsonschema import Draft202012Validator, FormatChecker

REPO_ROOT = Path(__file__).resolve().parents[3]
SCHEMA_PATH = REPO_ROOT / "schema" / "event.v1.json"
EVENT_SCHEMA = json.loads(SCHEMA_PATH.read_text(encoding="utf-8"))
VALIDATOR = Draft202012Validator(EVENT_SCHEMA, format_checker=FormatChecker())

FORBIDDEN_PAYLOAD_KEYS = frozenset(
    {
        "messages",
        "input",
        "prompt",
        "choices",
        "content",
        "response",
        "headers",
        "extra_headers",
        "api_key",
        "authorization",
    }
)


class FakeAPITimeoutError(Exception):
    pass


class FakeAPIStatusError(Exception):
    def __init__(self, message: str, *, status_code: int) -> None:
        super().__init__(message)
        self.status_code = status_code


class FakeSyncStream:
    def __init__(
        self,
        chunks: list[SimpleNamespace],
        error_after: tuple[int, BaseException] | None = None,
    ) -> None:
        self._chunks = chunks
        self._index = 0
        self._error_after = error_after
        self.closed = False
        self.entered = False
        self.exited = False
        self.request_id = "req_sync_123"

    def __iter__(self) -> FakeSyncStream:
        return self

    def __next__(self) -> SimpleNamespace:
        if self._error_after is not None and self._index == self._error_after[0]:
            raise self._error_after[1]
        if self._index >= len(self._chunks):
            raise StopIteration
        chunk = self._chunks[self._index]
        self._index += 1
        return chunk

    def __enter__(self) -> FakeSyncStream:
        self.entered = True
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.exited = True
        self.close()

    def close(self) -> None:
        self.closed = True


class FakeAsyncStream:
    def __init__(
        self,
        chunks: list[SimpleNamespace],
        error_after: tuple[int, BaseException] | None = None,
    ) -> None:
        self._chunks = chunks
        self._index = 0
        self._error_after = error_after
        self.closed = False
        self.entered = False
        self.exited = False
        self.request_id = "req_async_456"

    def __aiter__(self) -> FakeAsyncStream:
        return self

    async def __anext__(self) -> SimpleNamespace:
        await asyncio.sleep(0)
        if self._error_after is not None and self._index == self._error_after[0]:
            raise self._error_after[1]
        if self._index >= len(self._chunks):
            raise StopAsyncIteration
        chunk = self._chunks[self._index]
        self._index += 1
        return chunk

    async def __aenter__(self) -> FakeAsyncStream:
        self.entered = True
        return self

    async def __aexit__(self, exc_type, exc, tb) -> None:
        self.exited = True
        await self.close()

    async def close(self) -> None:
        self.closed = True

    async def aclose(self) -> None:
        self.closed = True


def read_jsonl(path: Path) -> list[dict]:
    if not path.exists():
        return []
    lines = [line.strip() for line in path.read_text(encoding="utf-8").splitlines() if line.strip()]
    return [json.loads(line) for line in lines]


def assert_valid_event(tc: unittest.TestCase, event: dict) -> None:
    errors = sorted(VALIDATOR.iter_errors(event), key=lambda e: list(e.path))
    tc.assertEqual(
        errors,
        [],
        f"Event failed schema validation: {[e.message for e in errors]} | event={event}",
    )


def assert_zero_payload(
    tc: unittest.TestCase,
    raw_jsonl: str,
    sentinels: dict[str, str],
) -> None:
    for label, value in sentinels.items():
        tc.assertNotIn(value, raw_jsonl, f"Sentinel leaked for {label}!")
    for line in raw_jsonl.splitlines():
        if line.strip():
            event = json.loads(line)
            assert_valid_event(tc, event)
            tc.assertEqual(FORBIDDEN_PAYLOAD_KEYS.intersection(event.keys()), set())


class SDKTestCase(unittest.TestCase):
    """Base test case isolating ASHLINE_* env vars and creating a temporary log path."""

    extra_modules: dict[str, types.ModuleType] = {}

    def setUp(self) -> None:
        self._env_patch = mock.patch.dict(os.environ, {}, clear=False)
        self._env_patch.start()
        for key in ("ASHLINE_APP_ID", "ASHLINE_ENV", "ASHLINE_EXPORTER", "ASHLINE_LOG_PATH"):
            os.environ.pop(key, None)

        self._mod_patch = mock.patch.dict("sys.modules", self.extra_modules, clear=False)
        self._mod_patch.start()

        self._tmpdir = tempfile.TemporaryDirectory()
        self.log_path = Path(self._tmpdir.name) / "nested" / "events.jsonl"

    def tearDown(self) -> None:
        self._tmpdir.cleanup()
        self._mod_patch.stop()
        self._env_patch.stop()
