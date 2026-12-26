"""Tests for explicit ``ashline.instrument()`` / ``uninstrument()`` and reentrancy."""

from __future__ import annotations

import asyncio
import sys
from types import SimpleNamespace
from unittest import mock

import ashline
from _fake_sdks import SENTINELS, build_fake_sdks
from _helpers import (
    FakeSyncStream,
    SDKTestCase,
    assert_valid_event,
    assert_zero_payload,
    read_jsonl,
)


class InstrumentTests(SDKTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.mods, self.cls = build_fake_sdks()
        self._sdk_patch = mock.patch.dict(sys.modules, self.mods, clear=False)
        self._sdk_patch.start()

    def tearDown(self) -> None:
        ashline.uninstrument()
        self._sdk_patch.stop()
        super().tearDown()

    def test_idempotency_partial_and_exact_restore(self) -> None:
        orig_ant_create = self.cls["Messages"].create
        self.assertNotIn("create", self.cls["Completions"].__dict__)

        active1 = ashline.instrument("openai", "anthropic", app_id="app-v1", log_path=self.log_path)
        self.assertEqual(active1, ["openai", "anthropic"])
        self.assertIn("create", self.cls["Completions"].__dict__)

        active2 = ashline.instrument("openai", "anthropic", app_id="app-v2", log_path=self.log_path)
        self.assertEqual(active2, ["openai", "anthropic"])

        client = self.cls["OpenAI"]()
        client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 1)
        self.assertEqual(events[0]["app_id"], "app-v2")

        self.assertEqual(ashline.uninstrument("openai"), ["openai"])
        self.assertNotIn("create", self.cls["Completions"].__dict__)
        self.assertIsNot(self.cls["Messages"].create, orig_ant_create)

        self.assertEqual(ashline.uninstrument(), ["anthropic"])
        self.assertIs(self.cls["Messages"].create, orig_ant_create)
        self.assertEqual(ashline.uninstrument(), [])

        with self.assertLogs("ashline", level="WARNING"):
            self.assertEqual(ashline.instrument("unknown-sdk", log_path=self.log_path), [])

        with mock.patch.dict(
            sys.modules, {"mistralai.chat": None, "google.genai.models": None}, clear=False
        ):
            self.assertEqual(ashline.instrument("google", "mistral", log_path=self.log_path), [])

    def test_reentrancy_wrap_and_nested_calls_emit_once(self) -> None:
        ashline.instrument("openai", "anthropic", app_id="inst-app", log_path=self.log_path)
        raw_sync = self.cls["OpenAI"]()
        wrapped_sync = ashline.wrap(raw_sync, app_id="wrap-app", log_path=self.log_path)
        raw_async = self.cls["AsyncOpenAI"]()
        wrapped_async = ashline.wrap(raw_async, app_id="wrap-app", log_path=self.log_path)

        # wrap() + instrument(): sync, async, streaming, responses.stream
        wrapped_sync.chat.completions.create(model="gpt-4.1-mini", messages=[])
        list(wrapped_sync.chat.completions.create(model="gpt-4.1-mini", stream=True, messages=[]))
        with wrapped_sync.responses.stream(model="gpt-4.1-mini", input="hi"):
            pass

        async def _run_async() -> None:
            await wrapped_async.chat.completions.create(model="gpt-4.1-mini", messages=[])
            async for _ in await wrapped_async.chat.completions.create(
                model="gpt-4.1-mini", stream=True, messages=[]
            ):
                pass
            async with wrapped_async.responses.stream(model="gpt-4.1-mini", input="hi"):
                pass

        asyncio.run(_run_async())

        # Nested calls: beta.parse -> chat.completions.create, messages.stream -> messages.create
        beta = self.cls["BetaCompletions"](raw_sync.chat.completions)
        beta.parse(model="gpt-4.1-mini", messages=[])
        with self.cls["Anthropic"]().messages.stream(model="claude-sonnet-4-5", messages=[]):
            pass

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 8)
        for ev in events:
            assert_valid_event(self, ev)
        self.assertEqual(events[0]["app_id"], "wrap-app")
        self.assertIs(events[2]["is_stream"], True)
        self.assertIs(events[5]["is_stream"], True)
        self.assertEqual(events[7]["provider"], "anthropic")

    def test_sync_async_stream_zero_payload_and_base_url(self) -> None:
        ashline.instrument(app_id="all-app", log_path=self.log_path)

        # OpenAI-compatible base_url inference + no request mutation
        ds_client = self.cls["OpenAI"](base_url="https://api.deepseek.com/v1")
        req_kwargs = {
            "model": "deepseek-chat",
            "messages": [{"role": "user", "content": SENTINELS["prompt"]}],
        }
        ds_client.chat.completions.create(**req_kwargs)
        self.assertNotIn("stream_options", req_kwargs)

        # Streaming without usage skips event rather than fabricating 0 tokens
        def _no_usage_stream(self, *args, **kwargs):
            return FakeSyncStream([SimpleNamespace(model="gpt-4.1-mini", choices=[], usage=None)])

        ashline.uninstrument("openai")
        orig_create = self.cls["Completions"].create
        self.cls["Completions"].create = _no_usage_stream
        try:
            ashline.instrument("openai", app_id="all-app", log_path=self.log_path)
            stream_kwargs = {"model": "gpt-4.1-mini", "stream": True, "messages": []}
            list(self.cls["OpenAI"]().chat.completions.create(**stream_kwargs))
            self.assertNotIn("stream_options", stream_kwargs)
        finally:
            ashline.uninstrument("openai")
            self.cls["Completions"].create = orig_create

        # Google & Mistral sync + async + stream
        self.cls["Models"]().generate_content(
            model="gemini-2.5-flash", contents=SENTINELS["prompt"]
        )
        list(self.cls["Models"]().generate_content_stream(model="gemini-2.5-flash", contents="hi"))
        self.cls["Chat"]().complete(model="mistral-5-nano", messages=[])
        list(self.cls["Chat"]().stream(model="mistral-5-nano", messages=[]))

        async def _run_gm_async() -> None:
            await self.cls["AsyncModels"]().generate_content(
                model="gemini-2.5-flash", contents="hi"
            )
            await self.cls["Chat"]().complete_async(model="mistral-5-nano", messages=[])
            async for _ in await self.cls["Chat"]().stream_async(
                model="mistral-5-nano", messages=[]
            ):
                pass

        asyncio.run(_run_gm_async())

        raw = self.log_path.read_text(encoding="utf-8")
        assert_zero_payload(self, raw, SENTINELS)
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 8)
        self.assertEqual(events[0]["provider"], "deepseek")

    def test_fail_open_and_precedence(self) -> None:
        # 5-level precedence: context > wrap > instrument > env > default
        ashline.instrument(
            "openai",
            app_id="inst-app",
            env="inst-env",
            team="inst-team",
            log_path=self.log_path,
        )
        raw = self.cls["OpenAI"]()
        wrapped = ashline.wrap(
            raw, app_id="wrap-app", env="wrap-env", team="wrap-team", log_path=self.log_path
        )
        with ashline.context(app_id="ctx-app", env="ctx-env", team="ctx-team"):
            wrapped.chat.completions.create(model="gpt-4.1-mini", messages=[])
        wrapped.chat.completions.create(model="gpt-4.1-mini", messages=[])
        raw.chat.completions.create(model="gpt-4.1-mini", messages=[])

        ashline.uninstrument("openai")
        with mock.patch.dict(
            "os.environ", {"ASHLINE_APP_ID": "env-app", "ASHLINE_ENV": "env-env"}, clear=False
        ):
            ashline.instrument("openai", log_path=self.log_path)
            raw.chat.completions.create(model="gpt-4.1-mini", messages=[])
        ashline.uninstrument("openai")
        ashline.instrument("openai", log_path=self.log_path)
        raw.chat.completions.create(model="gpt-4.1-mini", messages=[])

        events = read_jsonl(self.log_path)
        self.assertEqual(
            [e["app_id"] for e in events],
            ["ctx-app", "wrap-app", "inst-app", "env-app", "default"],
        )
        self.assertEqual(
            [e.get("env") for e in events],
            ["ctx-env", "wrap-env", "inst-env", "env-env", None],
        )
        self.assertEqual(
            [e.get("team") for e in events],
            ["ctx-team", "wrap-team", "inst-team", None, None],
        )

        # Fail-open: exporter & extractor errors never break host call; LLM errors propagate
        def _boom(_event):
            raise RuntimeError("exporter boom")

        ashline.instrument("openai", exporter=_boom)
        with self.assertLogs("ashline", level="DEBUG"):
            resp = raw.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(resp.usage.prompt_tokens, 100)

        orig_err = ValueError("provider failure")
        ashline.uninstrument("openai")
        with mock.patch.object(self.cls["Completions"], "create", side_effect=orig_err):
            ashline.instrument("openai", log_path=self.log_path)
            with self.assertRaises(ValueError) as raised:
                raw.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertIs(raised.exception, orig_err)
