"""OpenAI adapter tests (chat.completions & responses, sync/async/streaming)."""

from __future__ import annotations

import asyncio
import types
from types import SimpleNamespace

import ashline
from _helpers import (
    FakeAPIStatusError,
    FakeAPITimeoutError,
    FakeAsyncStream,
    FakeSyncStream,
    SDKTestCase,
    assert_valid_event,
    assert_zero_payload,
    read_jsonl,
)


def _make_usage(
    prompt_tokens: int, completion_tokens: int, cached_tokens: int | None = None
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


def _make_responses_object(
    model: str = "gpt-4.1-mini",
    input_tokens: int = 180,
    output_tokens: int = 55,
    cached_tokens: int | None = None,
    output_text: str = "default responses text",
) -> SimpleNamespace:
    details = SimpleNamespace(cached_tokens=cached_tokens) if cached_tokens is not None else None
    return SimpleNamespace(
        model=model,
        usage=SimpleNamespace(
            input_tokens=input_tokens,
            output_tokens=output_tokens,
            input_tokens_details=details,
        ),
        output_text=output_text,
    )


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


def _fake_openai_module() -> types.ModuleType:
    mod = types.ModuleType("openai")
    mod.OpenAI = _FakeOpenAI
    mod.AsyncOpenAI = _FakeAsyncOpenAI
    mod.APITimeoutError = FakeAPITimeoutError
    mod.APIStatusError = FakeAPIStatusError
    return mod


class AshlineOpenAITests(SDKTestCase):
    extra_modules = {"openai": _fake_openai_module()}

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
        _, sent_kwargs = raw_client.chat.completions.calls[0]
        self.assertEqual(sent_kwargs["extra_headers"], {"X-Custom": "abc"})
        self.assertEqual(sent_kwargs["timeout"], 12.5)
        self.assertNotIn("stream_options", sent_kwargs)

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 1)
        ev = events[0]
        assert_valid_event(self, ev)
        self.assertEqual(ev["provider"], "openrouter")
        self.assertEqual(ev["model"], "gpt-4.1-mini-2025-04-14")
        self.assertEqual(ev["tokens_in"], 300)
        self.assertEqual(ev["tokens_out"], 75)
        self.assertEqual(ev["tokens_cached"], 120)
        self.assertEqual(ev["feature"], "refund-reply")
        self.assertIs(ev["is_stream"], False)
        self.assertEqual(ev["outcome_status"], "success")
        self.assertEqual(ev["sdk"], "ashline-python/0.3.0")
        self.assertTrue(ev["ts"].endswith("Z"))
        self.assertIsInstance(ev["latency_ms"], int)
        self.assertNotIn("status_code", ev)

    def test_sync_streaming_with_usage_and_without_usage(self) -> None:
        stream_with = FakeSyncStream(
            [
                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
                SimpleNamespace(
                    model="gpt-4.1-mini", choices=[], usage=_make_usage(200, 50, cached_tokens=40)
                ),
            ]
        )
        stream_without = FakeSyncStream(
            [
                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
            ]
        )
        streams = iter([stream_with, stream_without])
        raw_client = _FakeOpenAI(lambda *a, **kw: next(streams))
        client = ashline.wrap(raw_client, app_id="stream-app", log_path=self.log_path)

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
        self.assertTrue(stream_with.entered)
        self.assertTrue(stream_with.exited)
        self.assertTrue(stream_with.closed)

        with self.assertLogs("ashline", level="DEBUG") as cm:
            with ashline.context(feature="stream-no-usage"):
                list(client.chat.completions.create(model="gpt-4.1-mini", messages=[], stream=True))
        self.assertTrue(any("without usage" in msg for msg in cm.output))

        _, kwargs1 = raw_client.chat.completions.calls[0]
        _, kwargs2 = raw_client.chat.completions.calls[1]
        self.assertEqual(kwargs1["stream_options"], {"include_usage": True})
        self.assertNotIn("stream_options", kwargs2)

    def test_reasoning_and_capability_metadata_without_payload(self) -> None:
        secret = "STRUCTURED_SCHEMA_PRIVATE_771"
        response = _make_response()
        response.usage.completion_tokens_details = SimpleNamespace(reasoning_tokens=19)
        client = ashline.wrap(_FakeOpenAI(lambda *a, **kw: response), log_path=self.log_path)
        client.chat.completions.create(
            model="o4-mini",
            reasoning_effort="high",
            tools=[{"function": {"name": "private_tool", "parameters": {"x": secret}}}],
            response_format={"type": "json_schema", "json_schema": {"schema": secret}},
            messages=[{"content": secret}],
        )
        raw = self.log_path.read_text(encoding="utf-8")
        event = read_jsonl(self.log_path)[0]
        self.assertEqual(event["tokens_reasoning"], 19)
        self.assertEqual(event["reasoning_effort"], "high")
        self.assertIs(event["uses_tools"], True)
        self.assertIs(event["uses_structured_output"], True)
        assert_zero_payload(self, raw, {"schema": secret})

    def test_async_non_streaming_streaming_and_gather_isolation(self) -> None:
        async def _run() -> None:
            def handler(*args, **kwargs):
                if kwargs.get("stream") is True:
                    if kwargs.get("user") == "with-usage":
                        return FakeAsyncStream(
                            [
                                SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None),
                                SimpleNamespace(
                                    model="gpt-4.1-mini", choices=[], usage=_make_usage(90, 30)
                                ),
                            ]
                        )
                    return FakeAsyncStream(
                        [SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None)]
                    )

                async def _delayed():
                    await asyncio.sleep(0.01)
                    return _make_response(prompt_tokens=10, completion_tokens=5)

                return _delayed()

            raw_client = _FakeAsyncOpenAI(handler)
            client = ashline.wrap(raw_client, app_id="async-app", log_path=self.log_path)
            async with client:
                self.assertTrue(raw_client.entered)

                async def call_feat(feat: str, sess: str) -> None:
                    async with ashline.context(feature=feat, session_id=sess):
                        await asyncio.sleep(0.005)
                        await client.chat.completions.create(model="gpt-4.1-mini", messages=[])

                await asyncio.gather(
                    call_feat("feat-a", "sess-a"),
                    call_feat("feat-b", "sess-b"),
                    call_feat("feat-c", "sess-c"),
                )

                async with ashline.context(feature="async-stream-ok"):
                    async with await client.chat.completions.create(
                        model="gpt-4.1-mini", messages=[], stream=True, user="with-usage"
                    ) as stream:
                        self.assertEqual(stream.request_id, "req_async_456")
                        self.assertEqual(len([c async for c in stream]), 2)

                with self.assertLogs("ashline", level="DEBUG") as cm:
                    stream2 = await client.chat.completions.create(
                        model="gpt-4.1-mini", messages=[], stream=True, user="without-usage"
                    )
                    _ = [c async for c in stream2]
                    await stream2.aclose()
                self.assertTrue(any("without usage" in msg for msg in cm.output))
            self.assertTrue(raw_client.exited)

        asyncio.run(_run())
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 4)
        for ev in events:
            assert_valid_event(self, ev)
        self.assertEqual(
            {(e["feature"], e["session_id"]) for e in events if not e["is_stream"]},
            {("feat-a", "sess-a"), ("feat-b", "sess-b"), ("feat-c", "sess-c")},
        )

    def test_errors_timeouts_and_cancelled_error_recorded_and_reraised(self) -> None:
        status_err = FakeAPIStatusError("rate limited", status_code=429)
        c_status = ashline.wrap(
            _FakeOpenAI(lambda *a, **kw: (_ for _ in ()).throw(status_err)), log_path=self.log_path
        )
        with self.assertRaises(FakeAPIStatusError) as ctx_s:
            c_status.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertIs(ctx_s.exception, status_err)

        timeout_err = FakeAPITimeoutError("timed out")
        c_timeout = ashline.wrap(
            _FakeOpenAI(lambda *a, **kw: (_ for _ in ()).throw(timeout_err)),
            log_path=self.log_path,
        )
        with self.assertRaises(FakeAPITimeoutError):
            c_timeout.chat.completions.create(model="gpt-4.1-mini", messages=[])

        stream_err = FakeAPIStatusError("upstream failure", status_code=502)
        c_stream = ashline.wrap(
            _FakeOpenAI(
                lambda *a, **kw: FakeSyncStream(
                    [SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None)],
                    error_after=(1, stream_err),
                )
            ),
            log_path=self.log_path,
        )
        with self.assertRaises(FakeAPIStatusError):
            list(c_stream.chat.completions.create(model="gpt-4.1-mini", messages=[], stream=True))

        async def _run_async() -> None:
            async def _raise_cancel(*a, **kw):
                raise asyncio.CancelledError("cancelled")

            async def _raise_timeout(*a, **kw):
                raise TimeoutError("timed out")

            with self.assertRaises(asyncio.CancelledError):
                await ashline.wrap(
                    _FakeAsyncOpenAI(_raise_cancel), log_path=self.log_path
                ).chat.completions.create(model="gpt-4.1-mini", messages=[])
            with self.assertRaises(TimeoutError):
                await ashline.wrap(
                    _FakeAsyncOpenAI(_raise_timeout), log_path=self.log_path
                ).chat.completions.create(model="gpt-4.1-mini", messages=[])

        asyncio.run(_run_async())

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 5)
        for ev in events:
            assert_valid_event(self, ev)
        self.assertEqual(events[0]["status_code"], 429)
        self.assertEqual(events[1]["outcome_status"], "timeout")
        self.assertEqual(events[2]["status_code"], 502)
        self.assertIs(events[2]["is_stream"], True)
        self.assertEqual(events[3]["outcome_status"], "cancelled")
        self.assertEqual(events[4]["outcome_status"], "timeout")

    def test_zero_payload_and_schema_compliance(self) -> None:
        sentinels = {
            "messages": "SENTINEL_USER_MESSAGES_PAYLOAD_98765",
            "prompt": "SENTINEL_PROMPT_TEXT_54321",
            "response": "SENTINEL_ASSISTANT_REPLY_11223",
            "api_key": "SENTINEL_API_KEY_SK_LIVE_99999",
            "header": "SENTINEL_AUTH_HEADER_BEARER_77777",
        }
        client = ashline.wrap(
            _FakeOpenAI(
                lambda *a, **kw: _make_response(content=sentinels["response"]),
                api_key=sentinels["api_key"],
            ),
            app_id="privacy-check",
            log_path=self.log_path,
        )
        with ashline.context(feature="classify", env="prod", session_id="anon_1"):
            client.chat.completions.create(
                model="gpt-4.1-mini",
                messages=[{"role": "user", "content": sentinels["messages"]}],
                prompt=sentinels["prompt"],
                extra_headers={"Authorization": sentinels["header"]},
            )
        assert_zero_payload(self, self.log_path.read_text(encoding="utf-8"), sentinels)
