"""OpenAI Responses API adapter tests (sync/async/streaming/zero-payload)."""

from __future__ import annotations

import asyncio
from types import SimpleNamespace

import ashline
from _helpers import (
    FakeAPIStatusError,
    FakeAsyncStream,
    FakeSyncStream,
    SDKTestCase,
    assert_zero_payload,
    read_jsonl,
)
from test_openai import (
    _fake_openai_module,
    _FakeAsyncOpenAI,
    _FakeOpenAI,
    _make_responses_object,
)


class AshlineOpenAIResponsesTests(SDKTestCase):
    extra_modules = {"openai": _fake_openai_module()}

    def test_openai_responses_sync_async_and_streaming(self) -> None:
        sentinels = {
            "input": "SENTINEL_RESPONSES_INPUT_123",
            "output": "SENTINEL_RESPONSES_OUTPUT_456",
            "delta": "SENTINEL_RESPONSES_DELTA_SECRET",
            "api_key": "SENTINEL_RESPONSES_KEY_789",
            "header": "SENTINEL_RESPONSES_HEADER_000",
        }
        c_sync = ashline.wrap(
            _FakeOpenAI(
                responses_handler=lambda *a, **kw: _make_responses_object(
                    model="gpt-5-mini",
                    input_tokens=400,
                    output_tokens=90,
                    cached_tokens=150,
                    output_text=sentinels["output"],
                ),
                api_key=sentinels["api_key"],
            ),
            log_path=self.log_path,
        )
        with ashline.context(feature="summarize-v2"):
            r1 = c_sync.responses.create(
                model="gpt-5-mini",
                input=sentinels["input"],
                extra_headers={"Authorization": sentinels["header"]},
            )
        self.assertEqual(r1.output_text, sentinels["output"])

        c_no_usage = ashline.wrap(
            _FakeOpenAI(
                responses_handler=lambda *a, **kw: SimpleNamespace(model="gpt-5-mini", usage=None)
            ),
            log_path=self.log_path,
        )
        with self.assertLogs("ashline", level="DEBUG"):
            c_no_usage.responses.create(model="gpt-5-mini", input="hi")

        sync_events = [
            SimpleNamespace(
                type="response.created",
                response=SimpleNamespace(model="gpt-5-mini-2025-08-07", usage=None),
            ),
            SimpleNamespace(type="response.output_text.delta", delta=sentinels["delta"]),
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
        c_stream = ashline.wrap(
            _FakeOpenAI(responses_handler=lambda *a, **kw: FakeSyncStream(sync_events)),
            log_path=self.log_path,
        )
        self.assertEqual(len(list(c_stream.responses.create(model="gpt-5-mini", stream=True))), 3)

        async def _run_async() -> None:
            c_async = ashline.wrap(
                _FakeAsyncOpenAI(
                    responses_handler=lambda *a, **kw: _make_responses_object(
                        model="gpt-5", input_tokens=600, output_tokens=120, cached_tokens=200
                    )
                ),
                log_path=self.log_path,
            )
            await c_async.responses.create(model="gpt-5", input="q")

            ok_events = [
                SimpleNamespace(
                    type="response.incomplete",
                    response=_make_responses_object(
                        model="gpt-5-nano", input_tokens=200, output_tokens=30, cached_tokens=50
                    ),
                )
            ]
            c_ok = ashline.wrap(
                _FakeAsyncOpenAI(responses_handler=lambda *a, **kw: FakeAsyncStream(ok_events)),
                log_path=self.log_path,
            )
            async for _ in await c_ok.responses.create(model="gpt-5-nano", stream=True):
                pass

            err_stream = FakeAsyncStream(
                [SimpleNamespace(type="response.output_text.delta", delta="x")],
                error_after=(1, FakeAPIStatusError("boom", status_code=503)),
            )
            c_err = ashline.wrap(
                _FakeAsyncOpenAI(responses_handler=lambda *a, **kw: err_stream),
                log_path=self.log_path,
            )
            with self.assertRaises(FakeAPIStatusError):
                async for _ in await c_err.responses.create(model="gpt-5", stream=True):
                    pass

        asyncio.run(_run_async())

        assert_zero_payload(self, self.log_path.read_text(encoding="utf-8"), sentinels)
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 5)
        self.assertEqual(events[0]["tokens_in"], 400)
        self.assertEqual(events[1]["model"], "gpt-5-mini-2025-08-07")
        self.assertEqual(events[2]["model"], "gpt-5")
        self.assertEqual(events[3]["model"], "gpt-5-nano")
        self.assertEqual(events[4]["status_code"], 503)

    def test_responses_reasoning_metadata_and_structured_output_detection(self) -> None:
        response = _make_responses_object()
        response.usage.output_tokens_details = SimpleNamespace(reasoning_tokens=23)
        client = ashline.wrap(
            _FakeOpenAI(responses_handler=lambda *a, **kw: response), log_path=self.log_path
        )
        client.responses.create(
            model="o3-mini",
            reasoning={"effort": "xhigh"},
            text={"format": {"type": "json_schema", "schema": {"secret": "do-not-log"}}},
            input="private input",
        )
        raw = self.log_path.read_text(encoding="utf-8")
        event = read_jsonl(self.log_path)[0]
        self.assertEqual(event["tokens_reasoning"], 23)
        self.assertEqual(event["reasoning_effort"], "xhigh")
        self.assertIs(event["uses_structured_output"], True)
        assert_zero_payload(self, raw, {"schema": "do-not-log", "input": "private input"})
