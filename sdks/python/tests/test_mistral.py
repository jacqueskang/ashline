"""Mistral AI (``mistralai``) adapter tests (sync/async complete & stream, zero-payload)."""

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


def _make_mistral_usage(
    prompt_tokens: int = 120,
    completion_tokens: int = 40,
    cached_tokens: int | None = None,
) -> SimpleNamespace:
    details = SimpleNamespace(cached_tokens=cached_tokens) if cached_tokens is not None else None
    return SimpleNamespace(
        prompt_tokens=prompt_tokens,
        completion_tokens=completion_tokens,
        prompt_tokens_details=details,
    )


def _make_mistral_response(
    model: str = "mistral-5-nano",
    prompt_tokens: int = 120,
    completion_tokens: int = 40,
    cached_tokens: int | None = None,
    content: str = "default mistral reply",
) -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=_make_mistral_usage(prompt_tokens, completion_tokens, cached_tokens),
        choices=[SimpleNamespace(message=SimpleNamespace(content=content))],
    )


def _make_completion_event(
    model: str = "mistral-5-nano",
    usage: SimpleNamespace | None = None,
    delta_content: str = "delta",
) -> SimpleNamespace:
    chunk = SimpleNamespace(
        model=model,
        usage=usage,
        choices=[SimpleNamespace(delta=SimpleNamespace(content=delta_content))],
    )
    return SimpleNamespace(data=chunk)


class _FakeMistralSDKError(Exception):
    def __init__(self, message: str, *, status_code: int) -> None:
        super().__init__(message)
        self.raw_response = SimpleNamespace(status_code=status_code)


class _FakeMistralChat:
    def __init__(
        self,
        *,
        complete_handler=None,
        stream_handler=None,
        complete_async_handler=None,
        stream_async_handler=None,
    ) -> None:
        self._complete = complete_handler or (lambda *a, **kw: _make_mistral_response())
        self._stream = stream_handler or (
            lambda *a, **kw: FakeSyncStream([_make_completion_event(usage=_make_mistral_usage())])
        )
        self._complete_async = complete_async_handler or (lambda *a, **kw: _make_mistral_response())
        self._stream_async = stream_async_handler or (
            lambda *a, **kw: FakeAsyncStream([_make_completion_event(usage=_make_mistral_usage())])
        )

    def complete(self, *args, **kwargs):
        return self._complete(*args, **kwargs)

    def stream(self, *args, **kwargs):
        return self._stream(*args, **kwargs)

    async def complete_async(self, *args, **kwargs):
        result = self._complete_async(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result

    async def stream_async(self, *args, **kwargs):
        result = self._stream_async(*args, **kwargs)
        if asyncio.iscoroutine(result):
            return await result
        return result


class _FakeMistral:
    def __init__(self, **chat_kwargs) -> None:
        self.chat = _FakeMistralChat(**chat_kwargs)
        self.custom_attr = "passthrough-mistral"
        self.entered = False
        self.exited = False
        self.aentered = False
        self.aexited = False

    def __enter__(self) -> _FakeMistral:
        self.entered = True
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.exited = True

    async def __aenter__(self) -> _FakeMistral:
        self.aentered = True
        return self

    async def __aexit__(self, exc_type, exc, tb) -> None:
        self.aexited = True


def _fake_mistral_module() -> types.ModuleType:
    mod = types.ModuleType("mistralai")
    mod.Mistral = _FakeMistral
    return mod


class AshlineMistralTests(SDKTestCase):
    extra_modules = {"mistralai": _fake_mistral_module()}

    def test_mistral_sync_complete_stream_and_zero_payload(self) -> None:
        sentinels = {
            "prompt": "SENTINEL_MISTRAL_PROMPT_111",
            "reply": "SENTINEL_MISTRAL_REPLY_222",
            "delta1": "SENTINEL_MISTRAL_DELTA_333",
            "delta2": "SENTINEL_MISTRAL_DELTA_444",
        }
        raw_client = _FakeMistral(
            complete_handler=lambda *a, **kw: _make_mistral_response(
                model="mistral-5-nano",
                prompt_tokens=240,
                completion_tokens=60,
                cached_tokens=80,
                content=sentinels["reply"],
            ),
            stream_handler=lambda *a, **kw: FakeSyncStream(
                [
                    _make_completion_event(
                        model="mistral-5-nano", usage=None, delta_content=sentinels["delta1"]
                    ),
                    _make_completion_event(
                        model="mistral-5-nano",
                        usage=_make_mistral_usage(150, 45),
                        delta_content=sentinels["delta2"],
                    ),
                ]
            ),
        )
        client = ashline.wrap(raw_client, app_id="mistral-app", log_path=self.log_path)
        self.assertEqual(client.custom_attr, "passthrough-mistral")

        with client:
            self.assertTrue(raw_client.entered)
            with ashline.context(feature="mistral-sync", session_id="sess_m1"):
                resp = client.chat.complete(
                    model="mistral-5-nano",
                    messages=[{"role": "user", "content": sentinels["prompt"]}],
                )
                self.assertEqual(resp.choices[0].message.content, sentinels["reply"])
                events_out = list(
                    client.chat.stream(
                        model="mistral-5-nano",
                        messages=[{"role": "user", "content": sentinels["prompt"]}],
                    )
                )
                self.assertEqual(len(events_out), 2)
        self.assertTrue(raw_client.exited)

        def _raise_sdk_error(*a, **kw):
            raise _FakeMistralSDKError("rate limited", status_code=429)

        err_client = ashline.wrap(
            _FakeMistral(complete_handler=_raise_sdk_error),
            app_id="mistral-app",
            log_path=self.log_path,
        )
        with self.assertRaises(_FakeMistralSDKError):
            err_client.chat.complete(model="mistral-5-nano", messages=[])

        assert_zero_payload(self, self.log_path.read_text(encoding="utf-8"), sentinels)
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "mistral")

        self.assertEqual(events[0]["model"], "mistral-5-nano")
        self.assertEqual(events[0]["tokens_in"], 240)
        self.assertEqual(events[0]["tokens_out"], 60)
        self.assertEqual(events[0]["tokens_cached"], 80)
        self.assertIs(events[0]["is_stream"], False)
        self.assertEqual(events[0]["outcome_status"], "success")
        self.assertEqual(events[0]["feature"], "mistral-sync")

        self.assertEqual(events[1]["model"], "mistral-5-nano")
        self.assertEqual(events[1]["tokens_in"], 150)
        self.assertEqual(events[1]["tokens_out"], 45)
        self.assertIs(events[1]["is_stream"], True)
        self.assertEqual(events[1]["outcome_status"], "success")

        self.assertEqual(events[2]["status_code"], 429)
        self.assertEqual(events[2]["outcome_status"], "error")

    def test_mistral_async_complete_stream_and_gather_isolation(self) -> None:
        raw_client = _FakeMistral(
            complete_async_handler=lambda *a, **kw: _make_mistral_response(
                model="mistral-5-nano",
                prompt_tokens=180,
                completion_tokens=30,
                content="SENTINEL_MISTRAL_ASYNC_REPLY",
            ),
            stream_async_handler=lambda *a, **kw: FakeAsyncStream(
                [
                    _make_completion_event(
                        model="mistral-5-nano", usage=None, delta_content="SENTINEL_ASYNC_D1"
                    ),
                    _make_completion_event(
                        model="mistral-5-nano",
                        usage=_make_mistral_usage(90, 25, cached_tokens=20),
                        delta_content="SENTINEL_ASYNC_D2",
                    ),
                ]
            ),
        )
        client = ashline.wrap(raw_client, app_id="mistral-async", log_path=self.log_path)

        async def _raise_cancel(*a, **kw):
            raise asyncio.CancelledError()

        async def _raise_timeout(*a, **kw):
            raise TimeoutError("timed out")

        cancel_client = ashline.wrap(
            _FakeMistral(complete_async_handler=_raise_cancel), log_path=self.log_path
        )
        timeout_client = ashline.wrap(
            _FakeMistral(stream_async_handler=_raise_timeout), log_path=self.log_path
        )

        async def _task_call(feature: str) -> None:
            async with ashline.context(feature=feature):
                await asyncio.sleep(0)
                await client.chat.complete_async(model="mistral-5-nano", messages=[])

        async def _run() -> None:
            async with client:
                self.assertTrue(raw_client.aentered)
                await asyncio.gather(_task_call("feat-m1"), _task_call("feat-m2"))
                async with ashline.context(feature="mistral-astream"):
                    stream = await client.chat.stream_async(model="mistral-5-nano", messages=[])
                    collected = [ev async for ev in stream]
                    self.assertEqual(len(collected), 2)
            self.assertTrue(raw_client.aexited)

            with self.assertRaises(asyncio.CancelledError):
                await cancel_client.chat.complete_async(model="mistral-5-nano", messages=[])
            with self.assertRaises(TimeoutError):
                await timeout_client.chat.stream_async(model="mistral-5-nano", messages=[])

        asyncio.run(_run())
        assert_zero_payload(
            self,
            self.log_path.read_text(encoding="utf-8"),
            {
                "async_reply": "SENTINEL_MISTRAL_ASYNC_REPLY",
                "d1": "SENTINEL_ASYNC_D1",
                "d2": "SENTINEL_ASYNC_D2",
            },
        )
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 5)
        for ev in events:
            assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], "mistral")

        self.assertEqual({events[0]["feature"], events[1]["feature"]}, {"feat-m1", "feat-m2"})
        self.assertEqual(events[2]["feature"], "mistral-astream")
        self.assertEqual(events[2]["tokens_in"], 90)
        self.assertEqual(events[2]["tokens_out"], 25)
        self.assertEqual(events[2]["tokens_cached"], 20)
        self.assertIs(events[2]["is_stream"], True)
        self.assertEqual(events[3]["outcome_status"], "cancelled")
        self.assertEqual(events[4]["outcome_status"], "timeout")
