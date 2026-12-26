"""Tests for explicit ``ashline.instrument()`` / ``uninstrument()`` and reentrancy."""

from __future__ import annotations

import asyncio
import sys
import types
from types import SimpleNamespace
from unittest import mock

import ashline
from _helpers import (
    FakeAsyncStream,
    FakeSyncStream,
    SDKTestCase,
    assert_valid_event,
    assert_zero_payload,
    read_jsonl,
)

SENTINELS = {
    "prompt": "SENTINEL_INST_PROMPT_991",
    "response": "SENTINEL_INST_RESP_992",
    "api_key": "sk-SENTINEL_INST_KEY_993",
}


def _chat_resp(model: str = "gpt-4.1-mini", tin: int = 100, tout: int = 40) -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=SimpleNamespace(
            prompt_tokens=tin, completion_tokens=tout, prompt_tokens_details=None
        ),
        choices=[SimpleNamespace(message=SimpleNamespace(content=SENTINELS["response"]))],
    )


def _responses_resp(model: str = "gpt-4.1-mini", tin: int = 80, tout: int = 30) -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=SimpleNamespace(input_tokens=tin, output_tokens=tout, input_tokens_details=None),
        output_text=SENTINELS["response"],
    )


def _anthropic_resp(model: str = "claude-sonnet-4-5") -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=SimpleNamespace(
            input_tokens=90,
            output_tokens=25,
            cache_read_input_tokens=10,
            cache_creation_input_tokens=5,
        ),
        content=[SimpleNamespace(text=SENTINELS["response"])],
    )


def _google_resp(model: str = "gemini-2.5-flash") -> SimpleNamespace:
    return SimpleNamespace(
        model_version=model,
        usage_metadata=SimpleNamespace(
            prompt_token_count=60,
            candidates_token_count=20,
            cached_content_token_count=15,
            thoughts_token_count=5,
            tool_use_prompt_token_count=0,
        ),
        text=SENTINELS["response"],
    )


def _mistral_resp(model: str = "mistral-5-nano") -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=SimpleNamespace(prompt_tokens=50, completion_tokens=15, cached_tokens=10),
        choices=[SimpleNamespace(message=SimpleNamespace(content=SENTINELS["response"]))],
    )


class _SyncStreamMgr:
    def __init__(self, final_resp: SimpleNamespace, on_enter=None) -> None:
        self._final_resp = final_resp
        self._on_enter = on_enter

    def __enter__(self) -> _SyncStreamMgr:
        if self._on_enter is not None:
            self._on_enter()
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        return None

    def get_final_response(self) -> SimpleNamespace:
        return self._final_resp

    def get_final_message(self) -> SimpleNamespace:
        return self._final_resp


class _AsyncStreamMgr:
    def __init__(self, final_resp: SimpleNamespace, on_enter=None) -> None:
        self._final_resp = final_resp
        self._on_enter = on_enter

    async def __aenter__(self) -> _AsyncStreamMgr:
        if self._on_enter is not None:
            await self._on_enter()
        return self

    async def __aexit__(self, exc_type, exc, tb) -> None:
        return None

    async def get_final_response(self) -> SimpleNamespace:
        return self._final_resp

    async def get_final_message(self) -> SimpleNamespace:
        return self._final_resp


def _build_fake_sdks() -> tuple[dict[str, types.ModuleType], dict[str, type]]:
    class _CompletionsBase:
        def create(self, *args, **kwargs):
            if kwargs.get("stream") is True:
                return FakeSyncStream(
                    [
                        SimpleNamespace(
                            model="gpt-4.1-mini",
                            choices=[SimpleNamespace(delta=SimpleNamespace(content="hi"))],
                            usage=None,
                        ),
                        SimpleNamespace(
                            model="gpt-4.1-mini",
                            choices=[],
                            usage=SimpleNamespace(
                                prompt_tokens=70, completion_tokens=30, prompt_tokens_details=None
                            ),
                        ),
                    ]
                )
            return _chat_resp()

    class Completions(_CompletionsBase):
        # Inherit `create` from base to test delattr restoration on subclass.
        def parse(self, *args, **kwargs):
            return self.create(*args, **kwargs)

    class AsyncCompletions:
        async def create(self, *args, **kwargs):
            if kwargs.get("stream") is True:
                return FakeAsyncStream(
                    [
                        SimpleNamespace(
                            model="gpt-4.1-mini",
                            choices=[],
                            usage=SimpleNamespace(
                                prompt_tokens=40, completion_tokens=15, prompt_tokens_details=None
                            ),
                        )
                    ]
                )
            return _chat_resp()

        async def parse(self, *args, **kwargs):
            return await self.create(*args, **kwargs)

    class BetaCompletions:
        def __init__(self, chat_completions: Completions) -> None:
            self._chat_completions = chat_completions

        def parse(self, *args, **kwargs):
            return self._chat_completions.create(*args, **kwargs)

    class AsyncBetaCompletions:
        def __init__(self, chat_completions: AsyncCompletions) -> None:
            self._chat_completions = chat_completions

        async def parse(self, *args, **kwargs):
            return await self._chat_completions.create(*args, **kwargs)

    class Responses:
        def create(self, *args, **kwargs):
            return _responses_resp()

        def stream(self, *args, **kwargs):
            return _SyncStreamMgr(_responses_resp())

    class AsyncResponses:
        async def create(self, *args, **kwargs):
            return _responses_resp()

        def stream(self, *args, **kwargs):
            return _AsyncStreamMgr(_responses_resp())

    class OpenAI:
        def __init__(self, base_url: str = "https://api.openai.com/v1") -> None:
            self.base_url = base_url
            comp = Completions()
            comp._client = self
            resp = Responses()
            resp._client = self
            self.chat = SimpleNamespace(completions=comp)
            self.responses = resp

    class AsyncOpenAI:
        def __init__(self, base_url: str = "https://api.openai.com/v1") -> None:
            self.base_url = base_url
            comp = AsyncCompletions()
            comp._client = self
            resp = AsyncResponses()
            resp._client = self
            self.chat = SimpleNamespace(completions=comp)
            self.responses = resp

    class Messages:
        def create(self, *args, **kwargs):
            return _anthropic_resp()

        def stream(self, *args, **kwargs):
            return _SyncStreamMgr(
                _anthropic_resp(),
                on_enter=lambda: self.create(model="claude-sonnet-4-5", stream=True),
            )

    class AsyncMessages:
        async def create(self, *args, **kwargs):
            return _anthropic_resp()

        def stream(self, *args, **kwargs):
            return _AsyncStreamMgr(
                _anthropic_resp(),
                on_enter=lambda: self.create(model="claude-sonnet-4-5", stream=True),
            )

    class Anthropic:
        def __init__(self) -> None:
            self.messages = Messages()

    class AsyncAnthropic:
        def __init__(self) -> None:
            self.messages = AsyncMessages()

    class Models:
        def generate_content(self, *args, **kwargs):
            return _google_resp()

        def generate_content_stream(self, *args, **kwargs):
            return FakeSyncStream([_google_resp()])

    class AsyncModels:
        async def generate_content(self, *args, **kwargs):
            return _google_resp()

        async def generate_content_stream(self, *args, **kwargs):
            return FakeAsyncStream([_google_resp()])

    class Chat:
        def complete(self, *args, **kwargs):
            return _mistral_resp()

        def stream(self, *args, **kwargs):
            return FakeSyncStream([SimpleNamespace(data=_mistral_resp())])

        async def complete_async(self, *args, **kwargs):
            return _mistral_resp()

        async def stream_async(self, *args, **kwargs):
            return FakeAsyncStream([SimpleNamespace(data=_mistral_resp())])

    openai_mod = types.ModuleType("openai")
    openai_mod.OpenAI = OpenAI
    openai_mod.AsyncOpenAI = AsyncOpenAI
    oai_chat = types.ModuleType("openai.resources.chat.completions")
    oai_chat.Completions = Completions
    oai_chat.AsyncCompletions = AsyncCompletions
    oai_beta = types.ModuleType("openai.resources.beta.chat.completions")
    oai_beta.Completions = BetaCompletions
    oai_beta.AsyncCompletions = AsyncBetaCompletions
    oai_resp = types.ModuleType("openai.resources.responses")
    oai_resp.Responses = Responses
    oai_resp.AsyncResponses = AsyncResponses

    ant_mod = types.ModuleType("anthropic")
    ant_mod.Anthropic = Anthropic
    ant_mod.AsyncAnthropic = AsyncAnthropic
    ant_msg = types.ModuleType("anthropic.resources.messages")
    ant_msg.Messages = Messages
    ant_msg.AsyncMessages = AsyncMessages

    g_models = types.ModuleType("google.genai.models")
    g_models.Models = Models
    g_models.AsyncModels = AsyncModels

    m_chat = types.ModuleType("mistralai.chat")
    m_chat.Chat = Chat

    mods = {
        "openai": openai_mod,
        "openai.resources.chat.completions": oai_chat,
        "openai.resources.beta.chat.completions": oai_beta,
        "openai.resources.responses": oai_resp,
        "anthropic": ant_mod,
        "anthropic.resources.messages": ant_msg,
        "google.genai.models": g_models,
        "mistralai.chat": m_chat,
    }
    classes = {
        "Completions": Completions,
        "AsyncCompletions": AsyncCompletions,
        "BetaCompletions": BetaCompletions,
        "Responses": Responses,
        "AsyncResponses": AsyncResponses,
        "OpenAI": OpenAI,
        "AsyncOpenAI": AsyncOpenAI,
        "Messages": Messages,
        "AsyncMessages": AsyncMessages,
        "Anthropic": Anthropic,
        "Models": Models,
        "AsyncModels": AsyncModels,
        "Chat": Chat,
    }
    return mods, classes


class InstrumentTests(SDKTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.mods, self.cls = _build_fake_sdks()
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
            self.assertEqual(
                ashline.instrument("google", "mistral", log_path=self.log_path), []
            )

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
