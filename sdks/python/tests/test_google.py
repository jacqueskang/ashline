"""Google GenAI (``google-genai``) adapter tests (sync & aio, streaming, thinking tokens)."""

from __future__ import annotations

import asyncio
import types
from types import SimpleNamespace

import ashline
from _helpers import (
    FakeAsyncStream,
    FakeSyncStream,
    SDKTestCase,
    assert_valid_event,
    assert_zero_payload,
    read_jsonl,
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
        usage_metadata=SimpleNamespace(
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
            lambda *a, **kw: FakeSyncStream([_make_google_response()])
        )

    def generate_content(self, *args, **kwargs):
        return self._handler(*args, **kwargs)

    def generate_content_stream(self, *args, **kwargs):
        return self._stream_handler(*args, **kwargs)


class _FakeGoogleAsyncModels:
    def __init__(self, handler=None, stream_handler=None) -> None:
        self._handler = handler or (lambda *a, **kw: _make_google_response())
        self._stream_handler = stream_handler or (
            lambda *a, **kw: FakeAsyncStream([_make_google_response()])
        )

    async def generate_content(self, *args, **kwargs):
        result = self._handler(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result

    async def generate_content_stream(self, *args, **kwargs):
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


class AshlineGoogleGenAITests(SDKTestCase):
    extra_modules = {"google.genai": _fake_google_genai_module()}

    def test_google_genai_sync_generate_content_and_streaming(self) -> None:
        sentinels = {
            "reply": "SENTINEL_GEMINI_SECRET",
            "prompt": "SENTINEL_PROMPT_SECRET",
            "part1": "SENTINEL_GEMINI_PART_1",
            "part2": "SENTINEL_GEMINI_PART_2",
        }
        raw_client = _FakeGoogleClient(
            handler=lambda *a, **kw: _make_google_response(
                model_version="gemini-2.5-flash",
                prompt_token_count=200,
                tool_use_prompt_token_count=30,
                candidates_token_count=60,
                thoughts_token_count=40,
                cached_content_token_count=100,
                text=sentinels["reply"],
            ),
            stream_handler=lambda *a, **kw: FakeSyncStream(
                [
                    _make_google_response(
                        model_version="gemini-2.5-flash",
                        prompt_token_count=150,
                        candidates_token_count=None,
                        text=sentinels["part1"],
                    ),
                    _make_google_response(
                        model_version="gemini-2.5-flash",
                        prompt_token_count=150,
                        candidates_token_count=45,
                        thoughts_token_count=15,
                        cached_content_token_count=50,
                        text=sentinels["part2"],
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
                    model="gemini-2.5-flash", contents=sentinels["prompt"]
                )
                self.assertEqual(resp.text, sentinels["reply"])
                chunks = list(
                    client.models.generate_content_stream(
                        "gemini-2.5-flash", contents="stream prompt"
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
        with self.assertRaises(_FakeGoogleAPIError):
            err_client.models.generate_content(model="gemini-2.5-pro", contents="hi")

        assert_zero_payload(self, self.log_path.read_text(encoding="utf-8"), sentinels)
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "google")
        self.assertEqual(events[0]["tokens_reasoning"], 40)
        self.assertEqual(events[0]["tokens_out"], 100)

        self.assertEqual(events[0]["tokens_in"], 230)
        self.assertEqual(events[0]["tokens_out"], 100)
        self.assertEqual(events[0]["tokens_cached"], 100)
        self.assertIs(events[0]["is_stream"], False)
        self.assertEqual(events[1]["tokens_in"], 150)
        self.assertEqual(events[1]["tokens_out"], 60)
        self.assertEqual(events[1]["tokens_cached"], 50)
        self.assertIs(events[1]["is_stream"], True)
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
            aio_stream_handler=lambda *a, **kw: FakeAsyncStream(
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
            _FakeGoogleClient(aio_handler=_raise_cancel), log_path=self.log_path
        )
        timeout_client = ashline.wrap(
            _FakeGoogleClient(aio_stream_handler=_raise_timeout), log_path=self.log_path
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
                    self.assertEqual(len([c async for c in stream]), 2)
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
        assert_zero_payload(
            self, self.log_path.read_text(encoding="utf-8"), {"aio_reply": "SENTINEL_AIO_REPLY"}
        )
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 5)
        self.assertEqual({events[0]["feature"], events[1]["feature"]}, {"feat-a", "feat-b"})
        self.assertEqual(events[0]["tokens_out"], 100)
        self.assertEqual(events[2]["feature"], "aio-stream")
        self.assertEqual(events[2]["tokens_out"], 40)
        self.assertEqual(events[3]["outcome_status"], "cancelled")
        self.assertEqual(events[4]["outcome_status"], "timeout")

    def test_google_genai_nested_config_capabilities_zero_payload(self) -> None:
        raw_client = _FakeGoogleClient(
            handler=lambda *a, **kw: _make_google_response(
                model_version="gemini-2.5-pro",
                prompt_token_count=100,
                candidates_token_count=20,
                thoughts_token_count=50,
            ),
            stream_handler=lambda *a, **kw: FakeSyncStream([]),
        )
        client = ashline.wrap(raw_client, app_id="gemini-cfg", log_path=self.log_path)
        client.models.generate_content(
            model="gemini-2.5-pro",
            contents="prompt",
            config={
                "tools": [{"function_declarations": [{"name": "SECRET_TOOL"}]}],
                "response_schema": {"title": "SECRET_SCHEMA"},
            },
        )
        client.models.generate_content(
            model="gemini-2.5-pro",
            contents="prompt",
            config=types.SimpleNamespace(tools=[], response_mime_type="text/plain"),
        )
        raw_text = self.log_path.read_text(encoding="utf-8")
        self.assertNotIn("SECRET_TOOL", raw_text)
        self.assertNotIn("SECRET_SCHEMA", raw_text)
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 2)
        self.assertIs(events[0]["uses_tools"], True)
        self.assertIs(events[0]["uses_structured_output"], True)
        self.assertEqual(events[0]["tokens_reasoning"], 50)
        self.assertIs(events[1]["uses_tools"], False)
        self.assertIs(events[1]["uses_structured_output"], False)
