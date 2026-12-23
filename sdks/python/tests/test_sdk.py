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


def _make_responses_usage(
    input_tokens: int,
    output_tokens: int,
    cached_tokens: int | None = None,
) -> SimpleNamespace:
    details = SimpleNamespace(cached_tokens=cached_tokens) if cached_tokens is not None else None
    return SimpleNamespace(
        input_tokens=input_tokens,
        output_tokens=output_tokens,
        input_tokens_details=details,
    )


def _make_responses_object(
    model: str = "gpt-4.1-mini",
    input_tokens: int = 180,
    output_tokens: int = 55,
    cached_tokens: int | None = None,
    output_text: str = "default responses text",
) -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=_make_responses_usage(input_tokens, output_tokens, cached_tokens),
        output_text=output_text,
    )


def _make_anthropic_usage(
    input_tokens: int | None = 100,
    output_tokens: int | None = 40,
    cache_read_input_tokens: int | None = None,
    cache_creation_input_tokens: int | None = None,
) -> SimpleNamespace:
    return SimpleNamespace(
        input_tokens=input_tokens,
        output_tokens=output_tokens,
        cache_read_input_tokens=cache_read_input_tokens,
        cache_creation_input_tokens=cache_creation_input_tokens,
    )


def _make_anthropic_message(
    model: str = "claude-sonnet-4-5",
    input_tokens: int = 100,
    output_tokens: int = 40,
    cache_read_input_tokens: int | None = None,
    cache_creation_input_tokens: int | None = None,
    content: str = "default anthropic reply",
) -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=_make_anthropic_usage(
            input_tokens=input_tokens,
            output_tokens=output_tokens,
            cache_read_input_tokens=cache_read_input_tokens,
            cache_creation_input_tokens=cache_creation_input_tokens,
        ),
        content=[SimpleNamespace(type="text", text=content)],
    )


class _FakeAPITimeoutError(Exception):
    pass


class _FakeAnthropicAPITimeoutError(Exception):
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
        responses_handler=None,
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
        self.responses = _FakeSyncCompletions(
            responses_handler or (lambda *a, **kw: _make_responses_object())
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
        responses_handler=None,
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
        self.responses = _FakeAsyncCompletions(
            responses_handler or (lambda *a, **kw: _make_responses_object())
        )

    async def __aenter__(self) -> _FakeAsyncOpenAI:
        self.entered = True
        return self

    async def __aexit__(self, exc_type, exc, tb) -> None:
        self.exited = True


class _FakeSyncMessageStream:
    def __init__(
        self,
        final_message: SimpleNamespace | None,
        text_chunks: list[str] | None = None,
        *,
        fail_get_final: BaseException | None = None,
    ) -> None:
        self._final_message = final_message
        self.text_stream = iter(text_chunks or ["hello ", "claude"])
        self._fail_get_final = fail_get_final
        self.final_called = False

    def get_final_message(self) -> SimpleNamespace | None:
        self.final_called = True
        if self._fail_get_final is not None:
            raise self._fail_get_final
        return self._final_message


class _FakeSyncMessageStreamManager:
    def __init__(
        self,
        stream: _FakeSyncMessageStream,
        *,
        enter_error: BaseException | None = None,
    ) -> None:
        self._stream = stream
        self._enter_error = enter_error
        self.exited = False

    def __enter__(self) -> _FakeSyncMessageStream:
        if self._enter_error is not None:
            raise self._enter_error
        return self._stream

    def __exit__(self, exc_type, exc, tb) -> None:
        self.exited = True


class _FakeAsyncMessageStream:
    def __init__(
        self,
        final_message: SimpleNamespace | None,
        text_chunks: list[str] | None = None,
        *,
        fail_get_final: BaseException | None = None,
    ) -> None:
        self._final_message = final_message
        self._text_chunks = text_chunks or ["async ", "claude"]
        self._fail_get_final = fail_get_final
        self.final_called = False

    @property
    async def text_stream(self):
        for part in self._text_chunks:
            await asyncio.sleep(0)
            yield part

    async def get_final_message(self) -> SimpleNamespace | None:
        await asyncio.sleep(0)
        self.final_called = True
        if self._fail_get_final is not None:
            raise self._fail_get_final
        return self._final_message


class _FakeAsyncMessageStreamManager:
    def __init__(
        self,
        stream: _FakeAsyncMessageStream,
        *,
        enter_error: BaseException | None = None,
    ) -> None:
        self._stream = stream
        self._enter_error = enter_error
        self.exited = False

    async def __aenter__(self) -> _FakeAsyncMessageStream:
        if self._enter_error is not None:
            raise self._enter_error
        return self._stream

    async def __aexit__(self, exc_type, exc, tb) -> None:
        self.exited = True


class _FakeSyncAnthropicMessages:
    def __init__(self, handler, stream_handler) -> None:
        self._handler = handler
        self._stream_handler = stream_handler
        self.calls: list[tuple[tuple, dict]] = []
        self.stream_calls: list[tuple[tuple, dict]] = []

    def create(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        return self._handler(*args, **kwargs)

    def stream(self, *args, **kwargs):
        self.stream_calls.append((args, kwargs))
        return self._stream_handler(*args, **kwargs)


class _FakeAsyncAnthropicMessages:
    def __init__(self, handler, stream_handler) -> None:
        self._handler = handler
        self._stream_handler = stream_handler
        self.calls: list[tuple[tuple, dict]] = []
        self.stream_calls: list[tuple[tuple, dict]] = []

    async def create(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        result = self._handler(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result

    def stream(self, *args, **kwargs):
        self.stream_calls.append((args, kwargs))
        return self._stream_handler(*args, **kwargs)


class _FakeAnthropic:
    def __init__(
        self,
        handler=None,
        *,
        stream_handler=None,
        api_key: str = "sk-ant-test",
        base_url: str = "https://api.anthropic.com",
    ) -> None:
        self.api_key = api_key
        self.base_url = base_url
        self.custom_attr = "anthropic-passthrough-sync"
        self.messages = _FakeSyncAnthropicMessages(
            handler or (lambda *a, **kw: _make_anthropic_message()),
            stream_handler
            or (
                lambda *a, **kw: _FakeSyncMessageStreamManager(
                    _FakeSyncMessageStream(_make_anthropic_message())
                )
            ),
        )


class _FakeAsyncAnthropic:
    def __init__(
        self,
        handler=None,
        *,
        stream_handler=None,
        api_key: str = "sk-ant-test",
        base_url: str = "https://api.anthropic.com",
    ) -> None:
        self.api_key = api_key
        self.base_url = base_url
        self.custom_attr = "anthropic-passthrough-async"
        self.messages = _FakeAsyncAnthropicMessages(
            handler or (lambda *a, **kw: _make_anthropic_message()),
            stream_handler
            or (
                lambda *a, **kw: _FakeAsyncMessageStreamManager(
                    _FakeAsyncMessageStream(_make_anthropic_message())
                )
            ),
        )


def _fake_openai_module() -> types.ModuleType:
    mod = types.ModuleType("openai")
    mod.OpenAI = _FakeOpenAI
    mod.AsyncOpenAI = _FakeAsyncOpenAI
    mod.APITimeoutError = _FakeAPITimeoutError
    mod.APIStatusError = _FakeAPIStatusError
    return mod


def _fake_anthropic_module() -> types.ModuleType:
    mod = types.ModuleType("anthropic")
    mod.Anthropic = _FakeAnthropic
    mod.AsyncAnthropic = _FakeAsyncAnthropic
    mod.APITimeoutError = _FakeAnthropicAPITimeoutError
    mod.APIStatusError = _FakeAPIStatusError
    return mod


def _make_google_usage(
    prompt_token_count: int | None = 100,
    candidates_token_count: int | None = 40,
    thoughts_token_count: int | None = None,
    cached_content_token_count: int | None = None,
    tool_use_prompt_token_count: int | None = None,
) -> SimpleNamespace:
    return SimpleNamespace(
        prompt_token_count=prompt_token_count,
        candidates_token_count=candidates_token_count,
        thoughts_token_count=thoughts_token_count,
        cached_content_token_count=cached_content_token_count,
        tool_use_prompt_token_count=tool_use_prompt_token_count,
    )


def _make_google_response(
    model_version: str | None = "gemini-2.5-flash",
    prompt_token_count: int | None = 100,
    candidates_token_count: int | None = 40,
    thoughts_token_count: int | None = None,
    cached_content_token_count: int | None = None,
    tool_use_prompt_token_count: int | None = None,
    text: str = "default gemini reply",
) -> SimpleNamespace:
    return SimpleNamespace(
        model_version=model_version,
        usage_metadata=_make_google_usage(
            prompt_token_count=prompt_token_count,
            candidates_token_count=candidates_token_count,
            thoughts_token_count=thoughts_token_count,
            cached_content_token_count=cached_content_token_count,
            tool_use_prompt_token_count=tool_use_prompt_token_count,
        ),
        text=text,
        candidates=[SimpleNamespace(content=SimpleNamespace(parts=[SimpleNamespace(text=text)]))],
    )


class _FakeGoogleAPIError(Exception):
    def __init__(self, message: str, *, code: int) -> None:
        super().__init__(message)
        self.code = code


class _FakeGoogleModels:
    def __init__(self, handler=None, stream_handler=None) -> None:
        self._handler = handler or (lambda *a, **kw: _make_google_response())
        self._stream_handler = stream_handler or (
            lambda *a, **kw: _FakeSyncStream([_make_google_response()])
        )
        self.calls: list[tuple[tuple, dict]] = []

    def generate_content(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        return self._handler(*args, **kwargs)

    def generate_content_stream(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        return self._stream_handler(*args, **kwargs)


class _FakeGoogleAsyncModels:
    def __init__(self, handler=None, stream_handler=None) -> None:
        self._handler = handler or (lambda *a, **kw: _make_google_response())
        self._stream_handler = stream_handler or (
            lambda *a, **kw: _FakeAsyncStream([_make_google_response()])
        )
        self.calls: list[tuple[tuple, dict]] = []

    async def generate_content(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        result = self._handler(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result

    async def generate_content_stream(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        result = self._stream_handler(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result


class _FakeGoogleAio:
    def __init__(self, handler=None, stream_handler=None) -> None:
        self.models = _FakeGoogleAsyncModels(handler=handler, stream_handler=stream_handler)
        self.entered = False
        self.exited = False

    async def __aenter__(self) -> _FakeGoogleAio:
        self.entered = True
        return self

    async def __aexit__(self, exc_type, exc, tb) -> None:
        self.exited = True


class _FakeGoogleClient:
    def __init__(
        self,
        handler=None,
        *,
        stream_handler=None,
        aio_handler=None,
        aio_stream_handler=None,
    ) -> None:
        self.models = _FakeGoogleModels(handler=handler, stream_handler=stream_handler)
        self.aio = _FakeGoogleAio(handler=aio_handler, stream_handler=aio_stream_handler)
        self.custom_attr = "passthrough-google"
        self.entered = False
        self.exited = False

    def __enter__(self) -> _FakeGoogleClient:
        self.entered = True
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.exited = True


def _fake_google_genai_module() -> types.ModuleType:
    mod = types.ModuleType("google.genai")
    mod.Client = _FakeGoogleClient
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
            sys.modules,
            {
                "openai": _fake_openai_module(),
                "anthropic": _fake_anthropic_module(),
                "google.genai": _fake_google_genai_module(),
            },
            clear=False,
        )
        self._openai_patch.start()

        self._tmpdir = tempfile.TemporaryDirectory()
        self.log_path = Path(self._tmpdir.name) / "nested" / "events.jsonl"

    def tearDown(self) -> None:
        self._tmpdir.cleanup()
        self._openai_patch.stop()
        self._env_patch.stop()

    def test_public_api_surface(self) -> None:
        self.assertEqual(set(ashline.__all__), {"__version__", "context", "record", "wrap"})
        self.assertEqual(ashline.__version__, "0.1.3")

    def test_import_without_openai_installed(self) -> None:
        with mock.patch.dict(sys.modules, {"openai": None}, clear=False):
            # Re-importing the already loaded package works without openai present.
            import importlib

            mod = importlib.reload(ashline)
            self.assertEqual(mod.__version__, "0.1.3")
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
        self.assertEqual(ev["sdk"], "ashline-python/0.1.3")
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

    def test_import_without_anthropic_installed_and_provider_override(self) -> None:
        with mock.patch.dict(sys.modules, {"openai": None, "anthropic": None}, clear=False):
            with self.assertRaises(TypeError):
                ashline.wrap(object())

        client = ashline.wrap(_FakeAnthropic(), provider="bedrock-claude", log_path=self.log_path)
        client.messages.create(model="claude-sonnet-4-5", max_tokens=64, messages=[])
        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 1)
        _assert_valid_event(self, events[0])
        self.assertEqual(events[0]["provider"], "bedrock-claude")

    def test_openai_responses_sync_and_async_non_streaming_and_zero_payload(self) -> None:
        sentinels = {
            "input": "SENTINEL_RESPONSES_INPUT_123",
            "output": "SENTINEL_RESPONSES_OUTPUT_456",
            "api_key": "SENTINEL_RESPONSES_KEY_789",
            "header": "SENTINEL_RESPONSES_HEADER_000",
        }
        raw_sync = _FakeOpenAI(
            responses_handler=lambda *a, **kw: _make_responses_object(
                model="gpt-5-mini",
                input_tokens=400,
                output_tokens=90,
                cached_tokens=150,
                output_text=sentinels["output"],
            ),
            api_key=sentinels["api_key"],
        )
        c_sync = ashline.wrap(raw_sync, app_id="resp-app", log_path=self.log_path)
        with ashline.context(feature="summarize-v2"):
            r1 = c_sync.responses.create(
                model="gpt-5-mini",
                input=sentinels["input"],
                extra_headers={"Authorization": sentinels["header"]},
            )
        self.assertEqual(r1.output_text, sentinels["output"])
        self.assertEqual(c_sync.custom_attr, "passthrough-sync")

        # Missing usage is skipped safely.
        raw_no_usage = _FakeOpenAI(
            responses_handler=lambda *a, **kw: SimpleNamespace(
                model="gpt-5-mini", usage=None, output_text="no usage"
            )
        )
        c_no_usage = ashline.wrap(raw_no_usage, log_path=self.log_path)
        with self.assertLogs("ashline", level="DEBUG"):
            c_no_usage.responses.create(model="gpt-5-mini", input="hi")

        async def _run_async() -> None:
            raw_async = _FakeAsyncOpenAI(
                responses_handler=lambda *a, **kw: _make_responses_object(
                    model="gpt-5",
                    input_tokens=600,
                    output_tokens=120,
                    cached_tokens=200,
                )
            )
            c_async = ashline.wrap(raw_async, app_id="resp-async", log_path=self.log_path)
            with ashline.context(feature="deep-qa"):
                r2 = await c_async.responses.create(model="gpt-5", input="question")
            self.assertEqual(r2.model, "gpt-5")

            # Cancelled & timeout paths
            async def _cancel(*a, **kw):
                raise asyncio.CancelledError()

            async def _timeout(*a, **kw):
                raise _FakeAPITimeoutError("responses timed out")

            c_cancel = ashline.wrap(
                _FakeAsyncOpenAI(responses_handler=_cancel), log_path=self.log_path
            )
            with self.assertRaises(asyncio.CancelledError):
                await c_cancel.responses.create(model="gpt-5", input="q")

            c_timeout = ashline.wrap(
                _FakeAsyncOpenAI(responses_handler=_timeout), log_path=self.log_path
            )
            with self.assertRaises(_FakeAPITimeoutError):
                await c_timeout.responses.create(model="gpt-5", input="q")

        asyncio.run(_run_async())

        raw_jsonl = self.log_path.read_text(encoding="utf-8")
        for label, value in sentinels.items():
            self.assertNotIn(value, raw_jsonl, f"Sentinel leaked for {label}!")

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 4)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "openai")
            self.assertIs(ev["is_stream"], False)

        self.assertEqual(events[0]["model"], "gpt-5-mini")
        self.assertEqual(events[0]["tokens_in"], 400)
        self.assertEqual(events[0]["tokens_out"], 90)
        self.assertEqual(events[0]["tokens_cached"], 150)
        self.assertEqual(events[0]["feature"], "summarize-v2")

        self.assertEqual(events[1]["model"], "gpt-5")
        self.assertEqual(events[1]["tokens_in"], 600)
        self.assertEqual(events[1]["tokens_out"], 120)
        self.assertEqual(events[1]["tokens_cached"], 200)
        self.assertEqual(events[1]["feature"], "deep-qa")

        self.assertEqual(events[2]["outcome_status"], "cancelled")
        self.assertEqual(events[3]["outcome_status"], "timeout")

    def test_openai_responses_streaming_sync_and_async(self) -> None:
        delta_sentinel = "SENTINEL_RESPONSES_DELTA_SECRET"
        sync_events = [
            SimpleNamespace(
                type="response.created",
                response=SimpleNamespace(model="gpt-5-mini-2025-08-07", usage=None),
            ),
            SimpleNamespace(type="response.output_text.delta", delta=delta_sentinel),
            SimpleNamespace(
                type="response.completed",
                response=_make_responses_object(
                    model="gpt-5-mini-2025-08-07",
                    input_tokens=320,
                    output_tokens=64,
                    cached_tokens=80,
                ),
            ),
        ]
        c_sync = ashline.wrap(
            _FakeOpenAI(responses_handler=lambda *a, **kw: _FakeSyncStream(sync_events)),
            log_path=self.log_path,
        )
        with ashline.context(feature="resp-stream"):
            seen = list(c_sync.responses.create(model="gpt-5-mini", input="hi", stream=True))
        self.assertEqual(len(seen), 3)

        # Async stream ending without usage is skipped.
        async def _run_async() -> None:
            no_usage_events = [
                SimpleNamespace(
                    type="response.created",
                    response=SimpleNamespace(model="gpt-5-mini", usage=None),
                ),
                SimpleNamespace(type="response.output_text.delta", delta="ignored"),
            ]
            c_empty = ashline.wrap(
                _FakeAsyncOpenAI(
                    responses_handler=lambda *a, **kw: _FakeAsyncStream(no_usage_events)
                ),
                log_path=self.log_path,
            )
            with self.assertLogs("ashline", level="DEBUG"):
                async for _ in await c_empty.responses.create(
                    model="gpt-5-mini", input="hi", stream=True
                ):
                    pass

            ok_events = [
                SimpleNamespace(
                    type="response.incomplete",
                    response=_make_responses_object(
                        model="gpt-5-nano",
                        input_tokens=200,
                        output_tokens=30,
                        cached_tokens=50,
                    ),
                ),
            ]
            c_ok = ashline.wrap(
                _FakeAsyncOpenAI(responses_handler=lambda *a, **kw: _FakeAsyncStream(ok_events)),
                log_path=self.log_path,
            )
            async for _ in await c_ok.responses.create(model="gpt-5-nano", input="hi", stream=True):
                pass

            err_stream = _FakeAsyncStream(
                [SimpleNamespace(type="response.output_text.delta", delta="x")],
                error_after=(1, _FakeAPIStatusError("boom", status_code=503)),
            )
            c_err = ashline.wrap(
                _FakeAsyncOpenAI(responses_handler=lambda *a, **kw: err_stream),
                log_path=self.log_path,
            )
            with self.assertRaises(_FakeAPIStatusError):
                async for _ in await c_err.responses.create(model="gpt-5", input="hi", stream=True):
                    pass

        asyncio.run(_run_async())

        raw_jsonl = self.log_path.read_text(encoding="utf-8")
        self.assertNotIn(delta_sentinel, raw_jsonl)

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "openai")
            self.assertIs(ev["is_stream"], True)

        self.assertEqual(events[0]["model"], "gpt-5-mini-2025-08-07")
        self.assertEqual(events[0]["tokens_in"], 320)
        self.assertEqual(events[0]["tokens_out"], 64)
        self.assertEqual(events[0]["tokens_cached"], 80)
        self.assertEqual(events[0]["outcome_status"], "success")

        self.assertEqual(events[1]["model"], "gpt-5-nano")
        self.assertEqual(events[1]["tokens_in"], 200)
        self.assertEqual(events[1]["tokens_out"], 30)
        self.assertEqual(events[1]["tokens_cached"], 50)

        self.assertEqual(events[2]["outcome_status"], "error")
        self.assertEqual(events[2]["status_code"], 503)

    def test_anthropic_messages_create_sync_and_async_with_cache_normalization(self) -> None:
        sentinels = {
            "system": "SENTINEL_ANTHROPIC_SYSTEM_111",
            "messages": "SENTINEL_ANTHROPIC_USER_222",
            "content": "SENTINEL_ANTHROPIC_REPLY_333",
            "api_key": "SENTINEL_ANTHROPIC_KEY_444",
        }
        raw_sync = _FakeAnthropic(
            handler=lambda *a, **kw: _make_anthropic_message(
                model="claude-3-5-sonnet-20241022",
                input_tokens=200,
                output_tokens=150,
                cache_read_input_tokens=800,
                cache_creation_input_tokens=100,
                content=sentinels["content"],
            ),
            api_key=sentinels["api_key"],
        )
        c_sync = ashline.wrap(raw_sync, app_id="claude-app", log_path=self.log_path)
        self.assertEqual(c_sync.custom_attr, "anthropic-passthrough-sync")
        with ashline.context(feature="doc-review", session_id="s-ant-1"):
            msg = c_sync.messages.create(
                model="claude-3-5-sonnet-20241022",
                system=sentinels["system"],
                max_tokens=256,
                messages=[{"role": "user", "content": sentinels["messages"]}],
            )
        self.assertEqual(msg.content[0].text, sentinels["content"])

        async def _run_async() -> None:
            raw_async = _FakeAsyncAnthropic(
                handler=lambda *a, **kw: _make_anthropic_message(
                    model="claude-haiku-4-5",
                    input_tokens=50,
                    output_tokens=20,
                    cache_read_input_tokens=None,
                    cache_creation_input_tokens=None,
                )
            )
            c_async = ashline.wrap(raw_async, app_id="claude-async", log_path=self.log_path)
            with ashline.context(feature="classify"):
                await c_async.messages.create(model="claude-haiku-4-5", max_tokens=64, messages=[])

            def _raise_timeout(*a, **kw):
                raise _FakeAnthropicAPITimeoutError("anthropic timeout")

            c_to = ashline.wrap(_FakeAsyncAnthropic(handler=_raise_timeout), log_path=self.log_path)
            with self.assertRaises(_FakeAnthropicAPITimeoutError):
                await c_to.messages.create(model="claude-sonnet-4-5", max_tokens=64, messages=[])

        asyncio.run(_run_async())

        raw_jsonl = self.log_path.read_text(encoding="utf-8")
        for label, value in sentinels.items():
            self.assertNotIn(value, raw_jsonl, f"Sentinel leaked for {label}!")

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "anthropic")
            self.assertIs(ev["is_stream"], False)

        # tokens_in = 200 (uncached) + 800 (cache_read) + 100 (cache_write) = 1100
        self.assertEqual(events[0]["model"], "claude-3-5-sonnet-20241022")
        self.assertEqual(events[0]["tokens_in"], 1100)
        self.assertEqual(events[0]["tokens_out"], 150)
        self.assertEqual(events[0]["tokens_cached"], 800)
        self.assertEqual(events[0]["tokens_cache_write"], 100)
        self.assertEqual(events[0]["feature"], "doc-review")

        self.assertEqual(events[1]["model"], "claude-haiku-4-5")
        self.assertEqual(events[1]["tokens_in"], 50)
        self.assertEqual(events[1]["tokens_out"], 20)
        self.assertNotIn("tokens_cached", events[1])
        self.assertNotIn("tokens_cache_write", events[1])

        self.assertEqual(events[2]["outcome_status"], "timeout")

    def test_anthropic_messages_create_stream_merges_events(self) -> None:
        delta_sentinel = "SENTINEL_ANTHROPIC_DELTA_555"
        sync_events = [
            SimpleNamespace(
                type="message_start",
                message=SimpleNamespace(
                    model="claude-sonnet-4-5",
                    usage=_make_anthropic_usage(
                        input_tokens=120,
                        output_tokens=0,
                        cache_read_input_tokens=300,
                        cache_creation_input_tokens=None,
                    ),
                ),
            ),
            SimpleNamespace(
                type="content_block_delta",
                delta=SimpleNamespace(type="text_delta", text=delta_sentinel),
            ),
            SimpleNamespace(
                type="message_delta",
                usage=_make_anthropic_usage(
                    input_tokens=None,
                    output_tokens=85,
                    cache_read_input_tokens=None,
                    cache_creation_input_tokens=50,
                ),
            ),
            SimpleNamespace(type="message_stop"),
        ]
        c_sync = ashline.wrap(
            _FakeAnthropic(handler=lambda *a, **kw: _FakeSyncStream(sync_events)),
            log_path=self.log_path,
        )
        with ashline.context(feature="ant-stream"):
            got = list(
                c_sync.messages.create(
                    model="claude-sonnet-4-5", max_tokens=200, messages=[], stream=True
                )
            )
        self.assertEqual(len(got), 4)

        async def _run_async() -> None:
            async_events = [
                SimpleNamespace(
                    type="message_start",
                    message=SimpleNamespace(
                        model="claude-3-7-sonnet-20250219",
                        usage=_make_anthropic_usage(
                            input_tokens=80,
                            output_tokens=1,
                            cache_read_input_tokens=0,
                            cache_creation_input_tokens=40,
                        ),
                    ),
                ),
                SimpleNamespace(
                    type="message_delta",
                    usage=_make_anthropic_usage(
                        input_tokens=None,
                        output_tokens=60,
                        cache_read_input_tokens=20,
                        cache_creation_input_tokens=None,
                    ),
                ),
            ]
            c_async = ashline.wrap(
                _FakeAsyncAnthropic(handler=lambda *a, **kw: _FakeAsyncStream(async_events)),
                log_path=self.log_path,
            )
            async for _ in await c_async.messages.create(
                model="claude-3-7-sonnet-20250219", max_tokens=200, messages=[], stream=True
            ):
                pass

        asyncio.run(_run_async())

        raw_jsonl = self.log_path.read_text(encoding="utf-8")
        self.assertNotIn(delta_sentinel, raw_jsonl)

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 2)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "anthropic")
            self.assertIs(ev["is_stream"], True)
            self.assertEqual(ev["outcome_status"], "success")

        # 120 + 300 + 50 = 470
        self.assertEqual(events[0]["tokens_in"], 470)
        self.assertEqual(events[0]["tokens_out"], 85)
        self.assertEqual(events[0]["tokens_cached"], 300)
        self.assertEqual(events[0]["tokens_cache_write"], 50)

        # 80 + 20 + 40 = 140
        self.assertEqual(events[1]["model"], "claude-3-7-sonnet-20250219")
        self.assertEqual(events[1]["tokens_in"], 140)
        self.assertEqual(events[1]["tokens_out"], 60)
        self.assertEqual(events[1]["tokens_cached"], 20)
        self.assertEqual(events[1]["tokens_cache_write"], 40)

    def test_anthropic_messages_stream_context_manager_sync_and_async(self) -> None:
        sync_stream = _FakeSyncMessageStream(
            _make_anthropic_message(
                model="claude-sonnet-4-5",
                input_tokens=150,
                output_tokens=75,
                cache_read_input_tokens=250,
                cache_creation_input_tokens=50,
                content="SENTINEL_MSG_STREAM_REPLY",
            ),
            text_chunks=["SENTINEL_CHUNK_A", "SENTINEL_CHUNK_B"],
        )
        c_sync = ashline.wrap(
            _FakeAnthropic(
                stream_handler=lambda *a, **kw: _FakeSyncMessageStreamManager(sync_stream)
            ),
            app_id="stream-ctx",
            log_path=self.log_path,
        )
        with ashline.context(feature="stream-summary"):
            with c_sync.messages.stream(
                model="claude-sonnet-4-5", max_tokens=256, messages=[]
            ) as stream:
                chunks = list(stream.text_stream)
        self.assertEqual(chunks, ["SENTINEL_CHUNK_A", "SENTINEL_CHUNK_B"])
        self.assertTrue(sync_stream.final_called)

        # Sync exception inside context manager records error and re-raises without calling final.
        err_stream = _FakeSyncMessageStream(_make_anthropic_message())
        c_sync_err = ashline.wrap(
            _FakeAnthropic(
                stream_handler=lambda *a, **kw: _FakeSyncMessageStreamManager(err_stream)
            ),
            log_path=self.log_path,
        )
        with self.assertRaises(_FakeAnthropicAPITimeoutError):
            with c_sync_err.messages.stream(model="claude-sonnet-4-5", max_tokens=64, messages=[]):
                raise _FakeAnthropicAPITimeoutError("mid-stream timeout")
        self.assertFalse(err_stream.final_called)

        async def _run_async() -> None:
            async_stream = _FakeAsyncMessageStream(
                _make_anthropic_message(
                    model="claude-haiku-4-5",
                    input_tokens=90,
                    output_tokens=30,
                    cache_read_input_tokens=10,
                    cache_creation_input_tokens=0,
                ),
                text_chunks=["a", "b"],
            )
            c_async = ashline.wrap(
                _FakeAsyncAnthropic(
                    stream_handler=lambda *a, **kw: _FakeAsyncMessageStreamManager(async_stream)
                ),
                log_path=self.log_path,
            )
            collected = []
            async with c_async.messages.stream(
                model="claude-haiku-4-5", max_tokens=64, messages=[]
            ) as s:
                async for part in s.text_stream:
                    collected.append(part)
            self.assertEqual(collected, ["a", "b"])
            self.assertTrue(async_stream.final_called)

            cancel_stream = _FakeAsyncMessageStream(_make_anthropic_message())
            c_cancel = ashline.wrap(
                _FakeAsyncAnthropic(
                    stream_handler=lambda *a, **kw: _FakeAsyncMessageStreamManager(cancel_stream)
                ),
                log_path=self.log_path,
            )
            with self.assertRaises(asyncio.CancelledError):
                async with c_cancel.messages.stream(
                    model="claude-haiku-4-5", max_tokens=64, messages=[]
                ):
                    raise asyncio.CancelledError()
            self.assertFalse(cancel_stream.final_called)

        asyncio.run(_run_async())

        raw_jsonl = self.log_path.read_text(encoding="utf-8")
        self.assertNotIn("SENTINEL_MSG_STREAM_REPLY", raw_jsonl)
        self.assertNotIn("SENTINEL_CHUNK_A", raw_jsonl)

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 4)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "anthropic")
            self.assertIs(ev["is_stream"], True)

        # 150 + 250 + 50 = 450
        self.assertEqual(events[0]["tokens_in"], 450)
        self.assertEqual(events[0]["tokens_out"], 75)
        self.assertEqual(events[0]["tokens_cached"], 250)
        self.assertEqual(events[0]["tokens_cache_write"], 50)
        self.assertEqual(events[0]["outcome_status"], "success")

        self.assertEqual(events[1]["outcome_status"], "timeout")

        # 90 + 10 + 0 = 100
        self.assertEqual(events[2]["model"], "claude-haiku-4-5")
        self.assertEqual(events[2]["tokens_in"], 100)
        self.assertEqual(events[2]["tokens_out"], 30)
        self.assertEqual(events[2]["tokens_cached"], 10)
        self.assertEqual(events[2]["tokens_cache_write"], 0)
        self.assertEqual(events[2]["outcome_status"], "success")

        self.assertEqual(events[3]["outcome_status"], "cancelled")

    def test_wrap_infers_provider_from_base_url(self) -> None:
        class _URLLike:
            def __init__(self, value: str) -> None:
                self._value = value

            def __str__(self) -> str:
                return self._value

        cases: list[tuple[str | _URLLike, str | None, str, str]] = [
            ("https://api.mistral.ai/v1", None, "mistral-5-nano", "mistral"),
            ("https://api.deepseek.com/v1", None, "deepseek-v4-flash", "deepseek"),
            ("https://api.x.ai/v1", None, "grok-4.5", "xai"),
            (
                "https://generativelanguage.googleapis.com/v1beta/openai/",
                None,
                "gemini-2.5-flash",
                "google",
            ),
            ("https://openrouter.ai/api/v1", None, "mistral/mistral-5-nano", "openrouter"),
            (_URLLike("https://api.mistral.ai/v1/"), None, "mistral-5-nano", "mistral"),
            ("https://llm.internal.corp/v1", None, "gpt-4.1-mini", "openai"),
            ("https://api.mistral.ai/v1", "custom-gw", "mistral-5-nano", "custom-gw"),
        ]

        for base_url, explicit_provider, model, _expected_provider in cases:
            with self.subTest(base_url=str(base_url), explicit_provider=explicit_provider):
                raw_client = _FakeOpenAI(
                    lambda *a, m=model, **kw: _make_response(model=m),
                    base_url=base_url,
                )
                client = ashline.wrap(
                    raw_client,
                    provider=explicit_provider,
                    log_path=self.log_path,
                )
                client.chat.completions.create(
                    model=model,
                    messages=[{"role": "user", "content": "hi"}],
                )

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), len(cases))
        for ev, (_, _, model, expected_provider) in zip(events, cases, strict=True):
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], expected_provider)
            self.assertEqual(ev["model"], model)

    def test_record_manual_event_and_context_precedence(self) -> None:
        with ashline.context(
            feature="doc-qa",
            team="platform",
            env="prod",
            session_id="sess_1",
            app_id="my-app",
        ):
            ashline.record(
                provider="mistral",
                model="mistral-5-nano",
                tokens_in=500,
                tokens_out=120,
                tokens_cached=200,
                latency_ms=310,
                is_stream=False,
                log_path=self.log_path,
            )
            ashline.record(
                provider="google",
                model="gemini-2.5-flash",
                tokens_in=100,
                tokens_out=25,
                feature="override-feat",
                app_id="override-app",
                log_path=self.log_path,
            )
            # Context must remain unchanged after explicit per-call overrides.
            ashline.record(
                provider="deepseek",
                model="deepseek-v4-flash",
                tokens_in=80,
                tokens_out=20,
                log_path=self.log_path,
            )

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            _assert_valid_event(self, ev)

        self.assertEqual(events[0]["provider"], "mistral")
        self.assertEqual(events[0]["model"], "mistral-5-nano")
        self.assertEqual(events[0]["tokens_in"], 500)
        self.assertEqual(events[0]["tokens_out"], 120)
        self.assertEqual(events[0]["tokens_cached"], 200)
        self.assertEqual(events[0]["latency_ms"], 310)
        self.assertIs(events[0]["is_stream"], False)
        self.assertEqual(events[0]["feature"], "doc-qa")
        self.assertEqual(events[0]["team"], "platform")
        self.assertEqual(events[0]["env"], "prod")
        self.assertEqual(events[0]["session_id"], "sess_1")
        self.assertEqual(events[0]["app_id"], "my-app")
        self.assertEqual(events[0]["outcome_status"], "success")

        self.assertEqual(events[1]["feature"], "override-feat")
        self.assertEqual(events[1]["app_id"], "override-app")
        self.assertEqual(events[1]["team"], "platform")

        self.assertEqual(events[2]["feature"], "doc-qa")
        self.assertEqual(events[2]["app_id"], "my-app")

        buf = io.StringIO()
        with redirect_stdout(buf):
            ashline.record(
                provider="mistral",
                model="mistral-5-nano",
                tokens_in=10,
                tokens_out=5,
                exporter="stdout",
            )
        stdout_event = json.loads(buf.getvalue().strip())
        _assert_valid_event(self, stdout_event)
        self.assertEqual(stdout_event["provider"], "mistral")
        self.assertEqual(stdout_event["model"], "mistral-5-nano")

        # Fail-open: exporter errors must never propagate.
        with mock.patch("ashline._record.build_exporter", side_effect=RuntimeError("boom")):
            ashline.record(
                provider="mistral",
                model="mistral-5-nano",
                tokens_in=1,
                tokens_out=1,
                log_path=self.log_path,
            )

    def test_import_without_google_genai_installed(self) -> None:
        with mock.patch.dict(
            sys.modules,
            {"google.genai": None, "google.genai.client": None},
            clear=False,
        ):
            with self.assertRaises(TypeError):
                ashline.wrap(_FakeGoogleClient(), log_path=self.log_path)

    def test_google_genai_sync_generate_content_and_streaming(self) -> None:
        raw_client = _FakeGoogleClient(
            handler=lambda *a, **kw: _make_google_response(
                model_version="gemini-2.5-flash",
                prompt_token_count=200,
                tool_use_prompt_token_count=30,
                candidates_token_count=60,
                thoughts_token_count=40,
                cached_content_token_count=100,
                text="SENTINEL_GEMINI_SECRET",
            ),
            stream_handler=lambda *a, **kw: _FakeSyncStream(
                [
                    _make_google_response(
                        model_version="gemini-2.5-flash",
                        prompt_token_count=150,
                        candidates_token_count=None,
                        text="SENTINEL_GEMINI_PART_1",
                    ),
                    _make_google_response(
                        model_version="gemini-2.5-flash",
                        prompt_token_count=150,
                        candidates_token_count=45,
                        thoughts_token_count=15,
                        cached_content_token_count=50,
                        text="SENTINEL_GEMINI_PART_2",
                    ),
                ]
            ),
        )
        client = ashline.wrap(raw_client, app_id="gemini-app", log_path=self.log_path)
        self.assertEqual(client.custom_attr, "passthrough-google")

        with client:
            self.assertTrue(raw_client.entered)
            with ashline.context(feature="gemini-sync", session_id="sess_g1"):
                resp = client.models.generate_content(
                    model="gemini-2.5-flash",
                    contents="SENTINEL_PROMPT_SECRET",
                )
                self.assertEqual(resp.text, "SENTINEL_GEMINI_SECRET")
                chunks = list(
                    client.models.generate_content_stream(
                        "gemini-2.5-flash",
                        contents="SENTINEL_STREAM_PROMPT",
                    )
                )
                self.assertEqual(len(chunks), 2)
        self.assertTrue(raw_client.exited)

        def _raise_api_error(*a, **kw):
            raise _FakeGoogleAPIError("rate limited", code=429)

        err_client = ashline.wrap(
            _FakeGoogleClient(handler=_raise_api_error),
            app_id="gemini-app",
            log_path=self.log_path,
        )
        with ashline.context(feature="gemini-err"):
            with self.assertRaises(_FakeGoogleAPIError):
                err_client.models.generate_content(model="gemini-2.5-pro", contents="hi")

        raw_jsonl = self.log_path.read_text(encoding="utf-8")
        self.assertNotIn("SENTINEL_GEMINI_SECRET", raw_jsonl)
        self.assertNotIn("SENTINEL_PROMPT_SECRET", raw_jsonl)
        self.assertNotIn("SENTINEL_GEMINI_PART_1", raw_jsonl)
        self.assertNotIn("SENTINEL_GEMINI_PART_2", raw_jsonl)

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "google")

        self.assertEqual(events[0]["model"], "gemini-2.5-flash")
        self.assertEqual(events[0]["tokens_in"], 230)
        self.assertEqual(events[0]["tokens_out"], 100)
        self.assertEqual(events[0]["tokens_cached"], 100)
        self.assertIs(events[0]["is_stream"], False)
        self.assertEqual(events[0]["outcome_status"], "success")
        self.assertEqual(events[0]["feature"], "gemini-sync")

        self.assertEqual(events[1]["model"], "gemini-2.5-flash")
        self.assertEqual(events[1]["tokens_in"], 150)
        self.assertEqual(events[1]["tokens_out"], 60)
        self.assertEqual(events[1]["tokens_cached"], 50)
        self.assertIs(events[1]["is_stream"], True)
        self.assertEqual(events[1]["outcome_status"], "success")

        self.assertEqual(events[2]["model"], "gemini-2.5-pro")
        self.assertEqual(events[2]["status_code"], 429)
        self.assertEqual(events[2]["outcome_status"], "error")

    def test_google_genai_async_aio_generate_content_and_streaming(self) -> None:
        raw_client = _FakeGoogleClient(
            aio_handler=lambda *a, **kw: _make_google_response(
                model_version="gemini-2.5-pro",
                prompt_token_count=300,
                candidates_token_count=80,
                thoughts_token_count=20,
                cached_content_token_count=100,
                text="SENTINEL_AIO_REPLY",
            ),
            aio_stream_handler=lambda *a, **kw: _FakeAsyncStream(
                [
                    _make_google_response(
                        model_version="gemini-2.5-flash",
                        prompt_token_count=120,
                        candidates_token_count=None,
                    ),
                    _make_google_response(
                        model_version="gemini-2.5-flash",
                        prompt_token_count=120,
                        candidates_token_count=35,
                        thoughts_token_count=5,
                    ),
                ]
            ),
        )
        client = ashline.wrap(raw_client, app_id="gemini-aio", log_path=self.log_path)

        async def _raise_cancel(*a, **kw):
            raise asyncio.CancelledError()

        async def _raise_timeout(*a, **kw):
            raise TimeoutError("timed out")

        cancel_client = ashline.wrap(
            _FakeGoogleClient(aio_handler=_raise_cancel),
            app_id="gemini-aio",
            log_path=self.log_path,
        )
        timeout_client = ashline.wrap(
            _FakeGoogleClient(aio_stream_handler=_raise_timeout),
            app_id="gemini-aio",
            log_path=self.log_path,
        )

        async def _task_call(feature: str) -> None:
            async with ashline.context(feature=feature):
                await asyncio.sleep(0)
                await client.aio.models.generate_content(model="gemini-2.5-pro", contents="q")

        async def _run() -> None:
            await asyncio.gather(_task_call("feat-a"), _task_call("feat-b"))

            async with client.aio as aclient:
                self.assertTrue(raw_client.aio.entered)
                async with ashline.context(feature="aio-stream"):
                    stream = await aclient.models.generate_content_stream(
                        model="gemini-2.5-flash", contents="stream"
                    )
                    collected = [chunk async for chunk in stream]
                    self.assertEqual(len(collected), 2)
            self.assertTrue(raw_client.aio.exited)

            with self.assertRaises(asyncio.CancelledError):
                await cancel_client.aio.models.generate_content(
                    model="gemini-2.5-pro", contents="c"
                )
            with self.assertRaises(TimeoutError):
                await timeout_client.aio.models.generate_content_stream(
                    model="gemini-2.5-flash", contents="t"
                )

        asyncio.run(_run())

        events = _read_jsonl(self.log_path)
        self.assertEqual(len(events), 5)
        for ev in events:
            _assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "google")

        gather_features = {events[0]["feature"], events[1]["feature"]}
        self.assertEqual(gather_features, {"feat-a", "feat-b"})
        self.assertEqual(events[0]["tokens_in"], 300)
        self.assertEqual(events[0]["tokens_out"], 100)
        self.assertEqual(events[0]["tokens_cached"], 100)
        self.assertIs(events[0]["is_stream"], False)

        self.assertEqual(events[2]["feature"], "aio-stream")
        self.assertEqual(events[2]["tokens_in"], 120)
        self.assertEqual(events[2]["tokens_out"], 40)
        self.assertIs(events[2]["is_stream"], True)
        self.assertEqual(events[2]["outcome_status"], "success")

        self.assertEqual(events[3]["outcome_status"], "cancelled")
        self.assertIs(events[3]["is_stream"], False)

        self.assertEqual(events[4]["outcome_status"], "timeout")
        self.assertIs(events[4]["is_stream"], True)


if __name__ == "__main__":
    unittest.main()
