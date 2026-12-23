"""Unit tests for the Ashline thin Python SDK."""

from __future__ import annotations

import asyncio
import io
import json
import os
import sys
import tempfile
import threading
import types
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

import ashline
from jsonschema import Draft202012Validator, FormatChecker

REPO_ROOT = Path(__file__).resolve().parents[3]
SCHEMA_PATH = REPO_ROOT / "schema" / "event.v1.json"
EVENT_SCHEMA = json.loads(SCHEMA_PATH.read_text(encoding="utf-8"))
VALIDATOR = Draft202012Validator(EVENT_SCHEMA, format_checker=FormatChecker())


def _make_usage(
    prompt_tokens: int,
    completion_tokens: int,
    cached_tokens: int | None = None,
) -> SimpleNamespace:
    details = SimpleNamespace(cached_tokens=cached_tokens) if cached_tokens is not None else None
    return SimpleNamespace(
        prompt_tokens=prompt_tokens,
        completion_tokens=completion_tokens,
        prompt_tokens_details=details,
    )


def _make_response(
    model: str = "gpt-4.1-mini",
    prompt_tokens: int = 120,
    completion_tokens: int = 45,
    cached_tokens: int | None = None,
    content: str = "default response content",
) -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=_make_usage(prompt_tokens, completion_tokens, cached_tokens),
        choices=[SimpleNamespace(message=SimpleNamespace(content=content))],
    )


class _FakeAPITimeoutError(Exception):
    pass


class _FakeAPIStatusError(Exception):
    def __init__(self, message: str, *, status_code: int) -> None:
        super().__init__(message)
        self.status_code = status_code


class _FakeSyncStream:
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

    def __iter__(self) -> _FakeSyncStream:
        return self

    def __next__(self) -> SimpleNamespace:
        if self._error_after is not None and self._index == self._error_after[0]:
            raise self._error_after[1]
        if self._index >= len(self._chunks):
            raise StopIteration
        chunk = self._chunks[self._index]
        self._index += 1
        return chunk

    def __enter__(self) -> _FakeSyncStream:
        self.entered = True
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.exited = True
        self.close()

    def close(self) -> None:
        self.closed = True


class _FakeAsyncStream:
    def __init__(
        self,
        chunks: list[SimpleNamespace],
        error_after: tuple[int, BaseException] | None = None,
        has_aclose: bool = True,
    ) -> None:
        self._chunks = chunks
        self._index = 0
        self._error_after = error_after
        self.closed = False
        self.entered = False
        self.exited = False
        self.request_id = "req_async_456"
        self._has_aclose = has_aclose

    def __aiter__(self) -> _FakeAsyncStream:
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

    async def __aenter__(self) -> _FakeAsyncStream:
        self.entered = True
        return self

    async def __aexit__(self, exc_type, exc, tb) -> None:
        self.exited = True
        await self.close()

    async def close(self) -> None:
        self.closed = True

    async def aclose(self) -> None:
        self.closed = True


class _FakeSyncCompletions:
    def __init__(self, handler) -> None:
        self._handler = handler
        self.calls: list[tuple[tuple, dict]] = []

    def create(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        return self._handler(*args, **kwargs)


class _FakeAsyncCompletions:
    def __init__(self, handler) -> None:
        self._handler = handler
        self.calls: list[tuple[tuple, dict]] = []

    async def create(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        result = self._handler(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result


class _FakeOpenAI:
    def __init__(
        self,
        handler=None,
        *,
        api_key: str = "sk-test",
        base_url: str = "https://api.openai.com/v1",
    ) -> None:
        self.api_key = api_key
        self.base_url = base_url
        self.custom_attr = "passthrough-sync"
        self.entered = False
        self.exited = False
        self.chat = SimpleNamespace(
            completions=_FakeSyncCompletions(handler or (lambda *a, **kw: _make_response()))
        )

    def __enter__(self) -> _FakeOpenAI:
        self.entered = True
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.exited = True


class _FakeAsyncOpenAI:
    def __init__(
        self,
        handler=None,
        *,
        api_key: str = "sk-test",
        base_url: str = "https://api.openai.com/v1",
    ) -> None:
        self.api_key = api_key
        self.base_url = base_url
        self.custom_attr = "passthrough-async"
        self.entered = False
        self.exited = False
        self.chat = SimpleNamespace(
            completions=_FakeAsyncCompletions(handler or (lambda *a, **kw: _make_response()))
        )

    async def __aenter__(self) -> _FakeAsyncOpenAI:
        self.entered = True
        return self

    async def __aexit__(self, exc_type, exc, tb) -> None:
        self.exited = True


def _fake_openai_module() -> types.ModuleType:
    mod = types.ModuleType("openai")
    mod.OpenAI = _FakeOpenAI
    mod.AsyncOpenAI = _FakeAsyncOpenAI
    mod.APITimeoutError = _FakeAPITimeoutError
    mod.APIStatusError = _FakeAPIStatusError
    return mod


def _read_jsonl(path: Path) -> list[dict]:
    if not path.exists():
        return []
    lines = [line.strip() for line in path.read_text(encoding="utf-8").splitlines() if line.strip()]
    return [json.loads(line) for line in lines]


def _assert_valid_event(tc: unittest.TestCase, event: dict) -> None:
    errors = sorted(VALIDATOR.iter_errors(event), key=lambda e: list(e.path))
    tc.assertEqual(
        errors,
        [],
        f"Event failed schema validation: {[e.message for e in errors]} | event={event}",
    )


class AshlineSDKTests(unittest.TestCase):
    def setUp(self) -> None:
        self._env_patch = mock.patch.dict(os.environ, {}, clear=False)
        self._env_patch.start()
        for key in (
            "ASHLINE_APP_ID",
            "ASHLINE_ENV",
            "ASHLINE_EXPORTER",
            "ASHLINE_LOG_PATH",
        ):
            os.environ.pop(key, None)

        self._openai_patch = mock.patch.dict(
            sys.modules, {"openai": _fake_openai_module()}, clear=False
        )
        self._openai_patch.start()

        self._tmpdir = tempfile.TemporaryDirectory()
        self.log_path = Path(self._tmpdir.name) / "nested" / "events.jsonl"

    def tearDown(self) -> None:
        self._tmpdir.cleanup()
        self._openai_patch.stop()
        self._env_patch.stop()

    def test_public_api_surface(self) -> None:
        self.assertEqual(set(ashline.__all__), {"__version__", "context", "wrap"})
        self.assertEqual(ashline.__version__, "0.1.0")

    def test_import_without_openai_installed(self) -> None:
        with mock.patch.dict(sys.modules, {"openai": None}, clear=False):
            # Re-importing the already loaded package works without openai present.
            import importlib

            mod = importlib.reload(ashline)
            self.assertEqual(mod.__version__, "0.1.0")
            with self.assertRaises(TypeError):
                mod.wrap(object())

    def test_wrap_rejects_unsupported_client(self) -> None:
        class UnsupportedClient:
            pass

        with self.assertRaises(TypeError):
            ashline.wrap(UnsupportedClient())

    def test_sync_non_streaming_and_passthrough(self) -> None:
        raw_client = _FakeOpenAI(
            lambda *a, **kw: _make_response(
                model="gpt-4.1-mini-2025-04-14",
                prompt_tokens=300,
                completion_tokens=75,
                cached_tokens=120,
            ),
            api_key="sk-secret-key",
            base_url="https://gateway.example.com/v1",
        )
        client = ashline.wrap(
            raw_client,
            app_id="support-bot",
            team="cx",
            env="prod",
            provider="openrouter",
            exporter="file",
            log_path=self.log_path,
        )

        self.assertEqual(client.api_key, "sk-secret-key")
        self.assertEqual(client.base_url, "https://gateway.example.com/v1")
        self.assertEqual(client.custom_attr, "passthrough-sync")

        with client:
            self.assertTrue(raw_client.entered)
            with ashline.context(feature="refund-reply", session_id="sess_1"):
                resp = client.chat.completions.create(
                    model="gpt-4.1-mini",
                    messages=[{"role": "user", "content": "hello"}],
                    extra_headers={"X-Custom": "abc"},
                    timeout=12.5,
                )
        self.assertTrue(raw_client.exited)
        self.assertEqual(resp.choices[0].message.content, "default response content")

        # Request kwargs must be passed through unchanged.
        _, sent_kwargs = raw_client.chat.completions.calls[0]
        self.assertEqual(sent_kwargs["extra_headers"], {"X-Custom": "abc"})
        self.assertEqual(sent_kwargs["timeout"], 12.5)
        self.assertNotIn("stream_options", sent_kwargs)

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 1)
        ev = events[0]
        _assert_valid_event(self, ev)
        self.assertEqual(ev["schema_version"], "1")
        self.assertEqual(ev["app_id"], "support-bot")
        self.assertEqual(ev["provider"], "openrouter")
        self.assertEqual(ev["model"], "gpt-4.1-mini-2025-04-14")
        self.assertEqual(ev["tokens_in"], 300)
        self.assertEqual(ev["tokens_out"], 75)
        self.assertEqual(ev["tokens_cached"], 120)
        self.assertEqual(ev["feature"], "refund-reply")
        self.assertEqual(ev["team"], "cx")
        self.assertEqual(ev["env"], "prod")
        self.assertEqual(ev["session_id"], "sess_1")
        self.assertIs(ev["is_stream"], False)
        self.assertEqual(ev["outcome_status"], "success")
        self.assertEqual(ev["sdk"], "ashline-python/0.1.0")
        self.assertTrue(ev["ts"].endswith("Z"))
        self.assertIsInstance(ev["latency_ms"], int)
        self.assertNotIn("status_code", ev)
        self.assertNotIn("retry_count", ev)

    def test_sync_streaming_with_usage_and_without_usage(self) -> None:
        stream_with_usage = _FakeSyncStream(
            [
                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
                SimpleNamespace(
                    model="gpt-4.1-mini",
                    choices=[],
                    usage=_make_usage(200, 50, cached_tokens=40),
                ),
            ]
        )
        stream_without_usage = _FakeSyncStream(
            [
                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
            ]
        )
        streams = iter([stream_with_usage, stream_without_usage])
        raw_client = _FakeOpenAI(lambda *a, **kw: next(streams))
        client = ashline.wrap(raw_client, app_id="stream-app", log_path=self.log_path)

        # Case 1: streaming with usage via context manager.
        with ashline.context(feature="stream-usage"):
            with client.chat.completions.create(
                model="gpt-4.1-mini",
                messages=[{"role": "user", "content": "hi"}],
                stream=True,
                stream_options={"include_usage": True},
            ) as stream:
                self.assertEqual(stream.request_id, "req_sync_123")
                chunks = list(stream)

        self.assertEqual(len(chunks), 2)
        self.assertTrue(stream_with_usage.entered)
        self.assertTrue(stream_with_usage.exited)
        self.assertTrue(stream_with_usage.closed)

        # Case 2: streaming without usage must NOT emit a fake 0-token event.
        with self.assertLogs("ashline", level="DEBUG") as cm:
            with ashline.context(feature="stream-no-usage"):
                stream2 = client.chat.completions.create(
                    model="gpt-4.1-mini",
                    messages=[{"role": "user", "content": "hi"}],
                    stream=True,
                )
                list(stream2)
        self.assertTrue(any("without usage" in msg for msg in cm.output))

        # Verify request parameter stream_options was never injected or modified.
        _, kwargs1 = raw_client.chat.completions.calls[0]
        _, kwargs2 = raw_client.chat.completions.calls[1]
        self.assertEqual(kwargs1["stream_options"], {"include_usage": True})
        self.assertNotIn("stream_options", kwargs2)

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 1)
        ev = events[0]
        _assert_valid_event(self, ev)
        self.assertIs(ev["is_stream"], True)
        self.assertEqual(ev["outcome_status"], "success")
        self.assertEqual(ev["tokens_in"], 200)
        self.assertEqual(ev["tokens_out"], 50)
        self.assertEqual(ev["tokens_cached"], 40)
        self.assertEqual(ev["feature"], "stream-usage")

    def test_async_non_streaming_streaming_and_gather_isolation(self) -> None:
        async def _run() -> None:
            def handler(*args, **kwargs):
                if kwargs.get("stream") is True:
                    tag = kwargs.get("user")
                    if tag == "with-usage":
                        return _FakeAsyncStream(
                            [
                                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
                                SimpleNamespace(
                                    model="gpt-4.1-mini",
                                    choices=[],
                                    usage=_make_usage(90, 30),
                                ),
                            ]
                        )
                    return _FakeAsyncStream(
                        [SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None)]
                    )

                async def _delayed():
                    await asyncio.sleep(0.01)
                    return _make_response(
                        model="gpt-4.1-mini", prompt_tokens=10, completion_tokens=5
                    )

                return _delayed()

            raw_client = _FakeAsyncOpenAI(handler)
            client = ashline.wrap(raw_client, app_id="async-app", log_path=self.log_path)

            async with client:
                self.assertTrue(raw_client.entered)

                # Concurrent tasks with isolated contextvars.
                async def call_with_feature(feat: str, sess: str) -> None:
                    async with ashline.context(feature=feat, session_id=sess):
                        await asyncio.sleep(0.005)
                        await client.chat.completions.create(
                            model="gpt-4.1-mini",
                            messages=[{"role": "user", "content": feat}],
                        )

                await asyncio.gather(
                    call_with_feature("feat-a", "sess-a"),
                    call_with_feature("feat-b", "sess-b"),
                    call_with_feature("feat-c", "sess-c"),
                )

                # Async stream with usage via async with.
                async with ashline.context(feature="async-stream-ok"):
                    async with await client.chat.completions.create(
                        model="gpt-4.1-mini",
                        messages=[{"role": "user", "content": "s"}],
                        stream=True,
                        user="with-usage",
                    ) as stream:
                        self.assertEqual(stream.request_id, "req_async_456")
                        chunks = [c async for c in stream]
                        self.assertEqual(len(chunks), 2)

                # Async stream without usage via explicit aclose().
                with self.assertLogs("ashline", level="DEBUG") as cm:
                    async with ashline.context(feature="async-stream-empty"):
                        stream2 = await client.chat.completions.create(
                            model="gpt-4.1-mini",
                            messages=[{"role": "user", "content": "s"}],
                            stream=True,
                            user="without-usage",
                        )
                        _ = [c async for c in stream2]
                        await stream2.aclose()
                self.assertTrue(any("without usage" in msg for msg in cm.output))

            self.assertTrue(raw_client.exited)

        asyncio.run(_run())

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 4)
        for ev in events:
            _assert_valid_event(self, ev)

        non_stream = [e for e in events if e["is_stream"] is False]
        self.assertEqual(
            {(e["feature"], e["session_id"]) for e in non_stream},
            {("feat-a", "sess-a"), ("feat-b", "sess-b"), ("feat-c", "sess-c")},
        )

        stream_events = [e for e in events if e["is_stream"] is True]
        self.assertEqual(len(stream_events), 1)
        self.assertEqual(stream_events[0]["feature"], "async-stream-ok")
        self.assertEqual(stream_events[0]["tokens_in"], 90)
        self.assertEqual(stream_events[0]["tokens_out"], 30)

    def test_nested_context_merge_restore_and_precedence(self) -> None:
        os.environ["ASHLINE_APP_ID"] = "env-app"
        os.environ["ASHLINE_ENV"] = "env-stage"

        raw_client = _FakeOpenAI()
        client = ashline.wrap(
            raw_client,
            app_id="wrap-app",
            env="wrap-env",
            team="wrap-team",
            log_path=self.log_path,
        )

        with ashline.context(feature="outer", session_id="s1"):
            client.chat.completions.create(model="gpt-4.1-mini", messages=[])
            with ashline.context(
                feature="inner",
                app_id="ctx-app",
                team="ctx-team",
                env="ctx-env",
                session_id=None,  # must inherit "s1"
            ):
                client.chat.completions.create(model="gpt-4.1-mini", messages=[])
            # Exact restoration after inner exits.
            client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        # Outside all context scopes: falls back to wrap args.
        client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        # Env & default precedence when wrap args are omitted.
        env_client = ashline.wrap(_FakeOpenAI(), log_path=self.log_path)
        env_client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        os.environ.pop("ASHLINE_APP_ID", None)
        os.environ.pop("ASHLINE_ENV", None)
        default_client = ashline.wrap(_FakeOpenAI(), log_path=self.log_path)
        default_client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 6)
        for ev in events:
            _assert_valid_event(self, ev)

        e_outer, e_inner, e_restored, e_wrap, e_env, e_default = events

        self.assertEqual(e_outer["feature"], "outer")
        self.assertEqual(e_outer["session_id"], "s1")
        self.assertEqual(e_outer["app_id"], "wrap-app")
        self.assertEqual(e_outer["team"], "wrap-team")
        self.assertEqual(e_outer["env"], "wrap-env")

        self.assertEqual(e_inner["feature"], "inner")
        self.assertEqual(e_inner["session_id"], "s1")
        self.assertEqual(e_inner["app_id"], "ctx-app")
        self.assertEqual(e_inner["team"], "ctx-team")
        self.assertEqual(e_inner["env"], "ctx-env")

        self.assertEqual(e_restored["feature"], "outer")
        self.assertEqual(e_restored["session_id"], "s1")
        self.assertEqual(e_restored["app_id"], "wrap-app")
        self.assertEqual(e_restored["team"], "wrap-team")
        self.assertEqual(e_restored["env"], "wrap-env")

        self.assertNotIn("feature", e_wrap)
        self.assertNotIn("session_id", e_wrap)
        self.assertEqual(e_wrap["app_id"], "wrap-app")
        self.assertEqual(e_wrap["team"], "wrap-team")
        self.assertEqual(e_wrap["env"], "wrap-env")

        self.assertEqual(e_env["app_id"], "env-app")
        self.assertEqual(e_env["env"], "env-stage")
        self.assertNotIn("team", e_env)

        self.assertEqual(e_default["app_id"], "default")
        self.assertNotIn("env", e_default)
        self.assertEqual(e_default["provider"], "openai")

    def test_file_exporter_multithreaded_and_stdout_and_invalid_exporter(self) -> None:
        # Multithreaded file append atomicity.
        raw_client = _FakeOpenAI()
        client = ashline.wrap(raw_client, app_id="mt-app", exporter="file", log_path=self.log_path)
        num_threads = 10
        per_thread = 15

        def worker(tid: int) -> None:
            with ashline.context(feature=f"thread-{tid}"):
                for _ in range(per_thread):
                    client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        threads = [threading.Thread(target=worker, args=(i,)) for i in range(num_threads)]
        for t in threads:
            t.start()
        for t in threads:
            t.join()

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), num_threads * per_thread)
        for ev in events:
            _assert_valid_event(self, ev)

        # stdout exporter.
        buf = io.StringIO()
        stdout_client = ashline.wrap(_FakeOpenAI(), app_id="out-app", exporter="stdout")
        with redirect_stdout(buf):
            stdout_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        lines = [line for line in buf.getvalue().splitlines() if line.strip()]
        self.assertEqual(len(lines), 1)
        out_event = json.loads(lines[0])
        _assert_valid_event(self, out_event)
        self.assertEqual(out_event["app_id"], "out-app")

        # Invalid exporter warns once and degrades to no-op.
        noop_log = Path(self._tmpdir.name) / "should_not_exist.jsonl"
        with self.assertLogs("ashline", level="WARNING") as cm:
            bad_client = ashline.wrap(_FakeOpenAI(), exporter="invalid-dest", log_path=noop_log)
            bad_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
            bad_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(len(cm.output), 1)
        self.assertIn("invalid exporter", cm.output[0])
        self.assertFalse(noop_log.exists())

        # Env-driven exporter & log_path.
        env_log = Path(self._tmpdir.name) / "from_env" / "events.jsonl"
        os.environ["ASHLINE_EXPORTER"] = "file"
        os.environ["ASHLINE_LOG_PATH"] = str(env_log)
        env_client = ashline.wrap(_FakeOpenAI())
        env_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(len(_read_jsonl(env_log)), 1)

    def test_errors_timeouts_and_cancelled_error_recorded_and_reraised(self) -> None:
        # 1. Sync APIStatusError (429).
        status_err = _FakeAPIStatusError("rate limited", status_code=429)
        c_status = ashline.wrap(
            _FakeOpenAI(lambda *a, **kw: (_ for _ in ()).throw(status_err)),
            log_path=self.log_path,
        )
        with self.assertRaises(_FakeAPIStatusError) as ctx_status:
            c_status.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertIs(ctx_status.exception, status_err)

        # 2. Sync APITimeoutError.
        timeout_err = _FakeAPITimeoutError("request timed out")
        c_timeout = ashline.wrap(
            _FakeOpenAI(lambda *a, **kw: (_ for _ in ()).throw(timeout_err)),
            log_path=self.log_path,
        )
        with self.assertRaises(_FakeAPITimeoutError) as ctx_timeout:
            c_timeout.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertIs(ctx_timeout.exception, timeout_err)

        # 3. Sync mid-stream error.
        stream_err = _FakeAPIStatusError("upstream failure", status_code=502)
        c_stream_err = ashline.wrap(
            _FakeOpenAI(
                lambda *a, **kw: _FakeSyncStream(
                    [SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None)],
                    error_after=(1, stream_err),
                )
            ),
            log_path=self.log_path,
        )
        with self.assertRaises(_FakeAPIStatusError) as ctx_stream_err:
            stream = c_stream_err.chat.completions.create(
                model="gpt-4.1-mini", messages=[], stream=True
            )
            list(stream)
        self.assertIs(ctx_stream_err.exception, stream_err)

        # 4. Async CancelledError.
        async def _run_cancelled() -> None:
            cancelled = asyncio.CancelledError("task cancelled")

            async def _raise_cancel(*a, **kw):
                raise cancelled

            c_async = ashline.wrap(_FakeAsyncOpenAI(_raise_cancel), log_path=self.log_path)
            with self.assertRaises(asyncio.CancelledError):
                await c_async.chat.completions.create(model="gpt-4.1-mini", messages=[])

        asyncio.run(_run_cancelled())

        # 5. Async builtin TimeoutError.
        async def _run_timeout() -> None:
            async def _raise_timeout(*a, **kw):
                raise TimeoutError("timed out")

            c_async = ashline.wrap(_FakeAsyncOpenAI(_raise_timeout), log_path=self.log_path)
            with self.assertRaises(TimeoutError):
                await c_async.chat.completions.create(model="gpt-4.1-mini", messages=[])

        asyncio.run(_run_timeout())

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 5)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["tokens_in"], 0)
            self.assertEqual(ev["tokens_out"], 0)
            self.assertIsInstance(ev["latency_ms"], int)

        self.assertEqual(events[0]["outcome_status"], "error")
        self.assertEqual(events[0]["status_code"], 429)
        self.assertIs(events[0]["is_stream"], False)

        self.assertEqual(events[1]["outcome_status"], "timeout")
        self.assertNotIn("status_code", events[1])

        self.assertEqual(events[2]["outcome_status"], "error")
        self.assertEqual(events[2]["status_code"], 502)
        self.assertIs(events[2]["is_stream"], True)

        self.assertEqual(events[3]["outcome_status"], "cancelled")
        self.assertEqual(events[4]["outcome_status"], "timeout")

    def test_fail_open_when_log_path_unwritable_or_exporter_raises(self) -> None:
        # Point log_path inside an existing regular file so mkdir fails.
        blocker = Path(self._tmpdir.name) / "not_a_dir"
        blocker.write_text("blocker", encoding="utf-8")
        bad_path = blocker / "events.jsonl"

        client = ashline.wrap(_FakeOpenAI(), log_path=bad_path)
        with self.assertLogs("ashline", level="DEBUG"):
            resp = client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(resp.choices[0].message.content, "default response content")

        # Exporter throwing RuntimeError must not break host call or swallow original errors.
        with mock.patch(
            "ashline._exporter._FileExporter.emit",
            side_effect=RuntimeError("disk exploded"),
        ):
            c_ok = ashline.wrap(_FakeOpenAI(), log_path=self.log_path)
            with self.assertLogs("ashline", level="DEBUG"):
                resp2 = c_ok.chat.completions.create(model="gpt-4.1-mini", messages=[])
            self.assertEqual(resp2.usage.prompt_tokens, 120)

            orig = ValueError("original llm error")
            c_err = ashline.wrap(
                _FakeOpenAI(lambda *a, **kw: (_ for _ in ()).throw(orig)),
                log_path=self.log_path,
            )
            with self.assertRaises(ValueError) as raised:
                c_err.chat.completions.create(model="gpt-4.1-mini", messages=[])
            self.assertIs(raised.exception, orig)

    def test_zero_payload_and_schema_compliance(self) -> None:
        sentinels = {
            "messages": "SENTINEL_USER_MESSAGES_PAYLOAD_98765",
            "prompt": "SENTINEL_PROMPT_TEXT_54321",
            "response": "SENTINEL_ASSISTANT_REPLY_11223",
            "api_key": "SENTINEL_API_KEY_SK_LIVE_99999",
            "header": "SENTINEL_AUTH_HEADER_BEARER_77777",
        }
        raw_client = _FakeOpenAI(
            lambda *a, **kw: _make_response(
                model="gpt-4.1-mini",
                prompt_tokens=512,
                completion_tokens=128,
                cached_tokens=64,
                content=sentinels["response"],
            ),
            api_key=sentinels["api_key"],
        )
        client = ashline.wrap(
            raw_client, app_id="privacy-check", team="sec", log_path=self.log_path
        )
        with ashline.context(feature="classify", env="prod", session_id="anon_1"):
            client.chat.completions.create(
                model="gpt-4.1-mini",
                messages=[{"role": "user", "content": sentinels["messages"]}],
                prompt=sentinels["prompt"],
                extra_headers={"Authorization": sentinels["header"]},
            )

        raw_jsonl = self.log_path.read_text(encoding="utf-8")
        lines = [line for line in raw_jsonl.splitlines() if line.strip()]
        self.assertEqual(len(lines), 1)
        event = json.loads(lines[0])
        _assert_valid_event(self, event)

        forbidden_keys = {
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
        self.assertEqual(forbidden_keys.intersection(event.keys()), set())

        for label, value in sentinels.items():
            self.assertNotIn(value, raw_jsonl, f"Sentinel leaked for {label}!")


if __name__ == "__main__":
    unittest.main()
