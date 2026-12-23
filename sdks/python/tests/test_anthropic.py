"""Anthropic adapter tests (messages.create & messages.stream, sync/async/cache)."""

from __future__ import annotations

import asyncio
import types
from types import SimpleNamespace

import ashline
from _helpers import (
    FakeAPIStatusError,
    FakeAsyncStream,
    FakeSyncStream,
    SDKTestCase,
    assert_valid_event,
    assert_zero_payload,
    read_jsonl,
)


class _FakeAnthropicAPITimeoutError(Exception):
    pass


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


class _FakeSyncMessageStream:
    def __init__(
        self, final_message: SimpleNamespace | None, text_chunks: list[str] | None = None
    ) -> None:
        self._final_message = final_message
        self.text_stream = iter(text_chunks or ["hello ", "claude"])
        self.final_called = False

    def get_final_message(self) -> SimpleNamespace | None:
        self.final_called = True
        return self._final_message


class _FakeSyncMessageStreamManager:
    def __init__(self, stream: _FakeSyncMessageStream) -> None:
        self._stream = stream

    def __enter__(self) -> _FakeSyncMessageStream:
        return self._stream

    def __exit__(self, exc_type, exc, tb) -> None:
        return None


class _FakeAsyncMessageStream:
    def __init__(
        self, final_message: SimpleNamespace | None, text_chunks: list[str] | None = None
    ) -> None:
        self._final_message = final_message
        self._text_chunks = text_chunks or ["async ", "claude"]
        self.final_called = False

    @property
    async def text_stream(self):
        for part in self._text_chunks:
            await asyncio.sleep(0)
            yield part

    async def get_final_message(self) -> SimpleNamespace | None:
        await asyncio.sleep(0)
        self.final_called = True
        return self._final_message


class _FakeAsyncMessageStreamManager:
    def __init__(self, stream: _FakeAsyncMessageStream) -> None:
        self._stream = stream

    async def __aenter__(self) -> _FakeAsyncMessageStream:
        return self._stream

    async def __aexit__(self, exc_type, exc, tb) -> None:
        return None


class _FakeSyncAnthropicMessages:
    def __init__(self, handler, stream_handler) -> None:
        self._handler = handler
        self._stream_handler = stream_handler

    def create(self, *args, **kwargs):
        return self._handler(*args, **kwargs)

    def stream(self, *args, **kwargs):
        return self._stream_handler(*args, **kwargs)


class _FakeAsyncAnthropicMessages:
    def __init__(self, handler, stream_handler) -> None:
        self._handler = handler
        self._stream_handler = stream_handler

    async def create(self, *args, **kwargs):
        result = self._handler(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result

    def stream(self, *args, **kwargs):
        return self._stream_handler(*args, **kwargs)


class _FakeAnthropic:
    def __init__(self, handler=None, *, stream_handler=None, api_key: str = "sk-ant-test") -> None:
        self.api_key = api_key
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
    def __init__(self, handler=None, *, stream_handler=None, api_key: str = "sk-ant-test") -> None:
        self.api_key = api_key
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


def _fake_anthropic_module() -> types.ModuleType:
    mod = types.ModuleType("anthropic")
    mod.Anthropic = _FakeAnthropic
    mod.AsyncAnthropic = _FakeAsyncAnthropic
    mod.APITimeoutError = _FakeAnthropicAPITimeoutError
    mod.APIStatusError = FakeAPIStatusError
    return mod


class AshlineAnthropicTests(SDKTestCase):
    extra_modules = {"anthropic": _fake_anthropic_module()}

    def test_anthropic_messages_create_sync_and_async_with_cache_normalization(self) -> None:
        sentinels = {
            "system": "SENTINEL_ANTHROPIC_SYSTEM_111",
            "messages": "SENTINEL_ANTHROPIC_USER_222",
            "content": "SENTINEL_ANTHROPIC_REPLY_333",
            "api_key": "SENTINEL_ANTHROPIC_KEY_444",
        }
        c_sync = ashline.wrap(
            _FakeAnthropic(
                handler=lambda *a, **kw: _make_anthropic_message(
                    model="claude-3-5-sonnet-20241022",
                    input_tokens=200,
                    output_tokens=150,
                    cache_read_input_tokens=800,
                    cache_creation_input_tokens=100,
                    content=sentinels["content"],
                ),
                api_key=sentinels["api_key"],
            ),
            app_id="claude-app",
            log_path=self.log_path,
        )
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
            c_async = ashline.wrap(
                _FakeAsyncAnthropic(
                    handler=lambda *a, **kw: _make_anthropic_message(
                        model="claude-haiku-4-5", input_tokens=50, output_tokens=20
                    )
                ),
                app_id="claude-async",
                log_path=self.log_path,
            )
            with ashline.context(feature="classify"):
                await c_async.messages.create(model="claude-haiku-4-5", max_tokens=64, messages=[])

            def _raise_timeout(*a, **kw):
                raise _FakeAnthropicAPITimeoutError("anthropic timeout")

            c_to = ashline.wrap(_FakeAsyncAnthropic(handler=_raise_timeout), log_path=self.log_path)
            with self.assertRaises(_FakeAnthropicAPITimeoutError):
                await c_to.messages.create(model="claude-sonnet-4-5", max_tokens=64, messages=[])

        asyncio.run(_run_async())

        assert_zero_payload(self, self.log_path.read_text(encoding="utf-8"), sentinels)
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            self.assertEqual(ev["provider"], "anthropic")
            self.assertIs(ev["is_stream"], False)

        # tokens_in = 200 (uncached) + 800 (cache_read) + 100 (cache_write) = 1100
        self.assertEqual(events[0]["tokens_in"], 1100)
        self.assertEqual(events[0]["tokens_out"], 150)
        self.assertEqual(events[0]["tokens_cached"], 800)
        self.assertEqual(events[0]["tokens_cache_write"], 100)
        self.assertEqual(events[1]["tokens_in"], 50)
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
            _FakeAnthropic(handler=lambda *a, **kw: FakeSyncStream(sync_events)),
            log_path=self.log_path,
        )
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
                _FakeAsyncAnthropic(handler=lambda *a, **kw: FakeAsyncStream(async_events)),
                log_path=self.log_path,
            )
            async for _ in await c_async.messages.create(
                model="claude-3-7-sonnet-20250219", max_tokens=200, messages=[], stream=True
            ):
                pass

        asyncio.run(_run_async())

        assert_zero_payload(
            self, self.log_path.read_text(encoding="utf-8"), {"delta": delta_sentinel}
        )
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 2)
        self.assertEqual(events[0]["tokens_in"], 470)
        self.assertEqual(events[0]["tokens_out"], 85)
        self.assertEqual(events[0]["tokens_cached"], 300)
        self.assertEqual(events[0]["tokens_cache_write"], 50)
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
        with c_sync.messages.stream(
            model="claude-sonnet-4-5", max_tokens=256, messages=[]
        ) as stream:
            chunks = list(stream.text_stream)
        self.assertEqual(chunks, ["SENTINEL_CHUNK_A", "SENTINEL_CHUNK_B"])
        self.assertTrue(sync_stream.final_called)

        err_stream = _FakeSyncMessageStream(_make_anthropic_message())
        c_err = ashline.wrap(
            _FakeAnthropic(
                stream_handler=lambda *a, **kw: _FakeSyncMessageStreamManager(err_stream)
            ),
            log_path=self.log_path,
        )
        with self.assertRaises(_FakeAnthropicAPITimeoutError):
            with c_err.messages.stream(model="claude-sonnet-4-5", max_tokens=64, messages=[]):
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
            async with c_async.messages.stream(
                model="claude-haiku-4-5", max_tokens=64, messages=[]
            ) as s:
                self.assertEqual([part async for part in s.text_stream], ["a", "b"])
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

        assert_zero_payload(
            self,
            self.log_path.read_text(encoding="utf-8"),
            {"reply": "SENTINEL_MSG_STREAM_REPLY", "chunk": "SENTINEL_CHUNK_A"},
        )
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 4)
        for ev in events:
            assert_valid_event(self, ev)
            self.assertIs(ev["is_stream"], True)
        self.assertEqual(events[0]["tokens_in"], 450)
        self.assertEqual(events[1]["outcome_status"], "timeout")
        self.assertEqual(events[2]["tokens_in"], 100)
        self.assertEqual(events[2]["tokens_cache_write"], 0)
        self.assertEqual(events[3]["outcome_status"], "cancelled")
