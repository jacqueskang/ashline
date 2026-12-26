"""Core SDK tests: public API, contextvars, exporters, fail-open, record(), and base_url."""

from __future__ import annotations

import asyncio
import importlib
import io
import json
import os
import sys
import threading
import types
from contextlib import redirect_stdout
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

import ashline
from _helpers import FakeAsyncStream, FakeSyncStream, SDKTestCase, assert_valid_event, read_jsonl


class _MinCompletions:
    def __init__(self, handler) -> None:
        self._handler = handler

    def create(self, *args, **kwargs):
        return self._handler(*args, **kwargs)

    def parse(self, *args, **kwargs):
        return self._handler(*args, **kwargs)


def _min_response(model: str = "gpt-4.1-mini") -> SimpleNamespace:
    return SimpleNamespace(
        model=model,
        usage=SimpleNamespace(prompt_tokens=120, completion_tokens=45, prompt_tokens_details=None),
        choices=[SimpleNamespace(message=SimpleNamespace(content="default response content"))],
    )


class _MinOpenAI:
    def __init__(self, handler=None, *, base_url: object = "https://api.openai.com/v1") -> None:
        self.base_url = base_url
        self._handler = handler or (lambda *a, **kw: _min_response())
        self.chat = SimpleNamespace(completions=_MinCompletions(self._handler))
        self.responses = _MinCompletions(self._handler)

    def with_options(self, **kwargs):
        return _MinOpenAI(self._handler, base_url=self.base_url)

    def copy(self, **kwargs):
        return _MinOpenAI(self._handler, base_url=self.base_url)


class _MinAnthropic:
    def __init__(self) -> None:
        self.messages = _MinCompletions(
            lambda *a, **kw: SimpleNamespace(
                model="claude-sonnet-4-5",
                usage=SimpleNamespace(
                    input_tokens=100,
                    output_tokens=40,
                    cache_read_input_tokens=None,
                    cache_creation_input_tokens=None,
                ),
            )
        )


class _MinGoogleClient:
    pass


class _MinMistral:
    pass


def _build_modules() -> dict[str, types.ModuleType]:
    openai_mod = types.ModuleType("openai")
    openai_mod.OpenAI = _MinOpenAI
    openai_mod.AsyncOpenAI = type("AsyncOpenAI", (), {})
    ant_mod = types.ModuleType("anthropic")
    ant_mod.Anthropic = _MinAnthropic
    ant_mod.AsyncAnthropic = type("AsyncAnthropic", (), {})
    google_mod = types.ModuleType("google.genai")
    google_mod.Client = _MinGoogleClient
    mistral_mod = types.ModuleType("mistralai")
    mistral_mod.Mistral = _MinMistral
    return {
        "openai": openai_mod,
        "anthropic": ant_mod,
        "google.genai": google_mod,
        "mistralai": mistral_mod,
    }


class AshlineCoreTests(SDKTestCase):
    extra_modules = _build_modules()

    def test_public_api_surface(self) -> None:
        self.assertEqual(
            set(ashline.__all__),
            {"__version__", "context", "instrument", "record", "uninstrument", "wrap"},
        )
        self.assertEqual(ashline.__version__, "0.3.0")

    def test_import_without_optional_sdks_installed(self) -> None:
        with mock.patch.dict(sys.modules, {"openai": None}, clear=False):
            mod = importlib.reload(ashline)
            self.assertEqual(mod.__version__, "0.3.0")
            with self.assertRaises(TypeError):
                mod.wrap(object())

        with mock.patch.dict(sys.modules, {"openai": None, "anthropic": None}, clear=False):
            with self.assertRaises(TypeError):
                ashline.wrap(object())

        with mock.patch.dict(
            sys.modules, {"google.genai": None, "google.genai.client": None}, clear=False
        ):
            with self.assertRaises(TypeError):
                ashline.wrap(_MinGoogleClient(), log_path=self.log_path)

        with mock.patch.dict(sys.modules, {"mistralai": None, "mistralai.sdk": None}, clear=False):
            with self.assertRaises(TypeError):
                ashline.wrap(_MinMistral(), log_path=self.log_path)

        client = ashline.wrap(_MinAnthropic(), provider="bedrock-claude", log_path=self.log_path)
        client.messages.create(model="claude-sonnet-4-5", max_tokens=64, messages=[])
        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 1)
        assert_valid_event(self, events[0])
        self.assertEqual(events[0]["ashline"], "event.v1")
        self.assertEqual(events[0]["provider"], "bedrock-claude")

    def test_wrap_rejects_unsupported_client(self) -> None:
        class UnsupportedClient:
            pass

        with self.assertRaises(TypeError):
            ashline.wrap(UnsupportedClient())

    def test_nested_context_merge_restore_and_precedence(self) -> None:
        os.environ["ASHLINE_APP_ID"] = "env-app"
        os.environ["ASHLINE_ENV"] = "env-stage"

        client = ashline.wrap(
            _MinOpenAI(),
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
                session_id=None,
            ):
                client.chat.completions.create(model="gpt-4.1-mini", messages=[])
            client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        env_client = ashline.wrap(_MinOpenAI(), log_path=self.log_path)
        env_client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        os.environ.pop("ASHLINE_APP_ID", None)
        os.environ.pop("ASHLINE_ENV", None)
        default_client = ashline.wrap(_MinOpenAI(), log_path=self.log_path)
        default_client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 6)
        for ev in events:
            assert_valid_event(self, ev)

        e_outer, e_inner, e_restored, e_wrap, e_env, e_default = events
        self.assertEqual(e_outer["feature"], "outer")
        self.assertEqual(e_outer["session_id"], "s1")
        self.assertEqual(e_outer["app_id"], "wrap-app")
        self.assertEqual(e_inner["feature"], "inner")
        self.assertEqual(e_inner["session_id"], "s1")
        self.assertEqual(e_inner["app_id"], "ctx-app")
        self.assertEqual(e_inner["team"], "ctx-team")
        self.assertEqual(e_inner["env"], "ctx-env")
        self.assertEqual(e_restored["feature"], "outer")
        self.assertEqual(e_restored["app_id"], "wrap-app")
        self.assertNotIn("feature", e_wrap)
        self.assertEqual(e_wrap["app_id"], "wrap-app")
        self.assertEqual(e_env["app_id"], "env-app")
        self.assertEqual(e_env["env"], "env-stage")
        self.assertEqual(e_default["app_id"], "default")
        self.assertNotIn("env", e_default)
        self.assertEqual(e_default["provider"], "openai")

    def test_file_exporter_multithreaded_and_stdout_and_invalid_exporter(self) -> None:
        client = ashline.wrap(
            _MinOpenAI(), app_id="mt-app", exporter="file", log_path=self.log_path
        )
        num_threads, per_thread = 10, 15

        def worker(tid: int) -> None:
            with ashline.context(feature=f"thread-{tid}"):
                for _ in range(per_thread):
                    client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        threads = [threading.Thread(target=worker, args=(i,)) for i in range(num_threads)]
        for t in threads:
            t.start()
        for t in threads:
            t.join()

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), num_threads * per_thread)
        for ev in events:
            assert_valid_event(self, ev)

        buf = io.StringIO()
        stdout_client = ashline.wrap(_MinOpenAI(), app_id="out-app", exporter="stdout")
        with redirect_stdout(buf):
            stdout_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        lines = [line for line in buf.getvalue().splitlines() if line.strip()]
        self.assertEqual(len(lines), 1)
        out_event = json.loads(lines[0])
        assert_valid_event(self, out_event)
        self.assertEqual(out_event["app_id"], "out-app")

        noop_log = Path(self._tmpdir.name) / "should_not_exist.jsonl"
        with self.assertLogs("ashline", level="WARNING") as cm:
            bad_client = ashline.wrap(_MinOpenAI(), exporter="invalid-dest", log_path=noop_log)
            bad_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
            bad_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(len(cm.output), 1)
        self.assertIn("invalid exporter", cm.output[0])
        self.assertFalse(noop_log.exists())

        env_log = Path(self._tmpdir.name) / "from_env" / "events.jsonl"
        os.environ["ASHLINE_EXPORTER"] = "file"
        os.environ["ASHLINE_LOG_PATH"] = str(env_log)
        ashline.wrap(_MinOpenAI()).chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(len(read_jsonl(env_log)), 1)

    def test_fail_open_when_log_path_unwritable_or_exporter_raises(self) -> None:
        blocker = Path(self._tmpdir.name) / "not_a_dir"
        blocker.write_text("blocker", encoding="utf-8")
        bad_path = blocker / "events.jsonl"

        client = ashline.wrap(_MinOpenAI(), log_path=bad_path)
        with self.assertLogs("ashline", level="DEBUG"):
            resp = client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(resp.choices[0].message.content, "default response content")

        with mock.patch(
            "ashline._exporter._FileExporter.emit", side_effect=RuntimeError("disk exploded")
        ):
            c_ok = ashline.wrap(_MinOpenAI(), log_path=self.log_path)
            with self.assertLogs("ashline", level="DEBUG"):
                resp2 = c_ok.chat.completions.create(model="gpt-4.1-mini", messages=[])
            self.assertEqual(resp2.usage.prompt_tokens, 120)

            orig = ValueError("original llm error")
            c_err = ashline.wrap(
                _MinOpenAI(lambda *a, **kw: (_ for _ in ()).throw(orig)),
                log_path=self.log_path,
            )
            with self.assertRaises(ValueError) as raised:
                c_err.chat.completions.create(model="gpt-4.1-mini", messages=[])
            self.assertIs(raised.exception, orig)

    def test_wrap_infers_provider_from_base_url(self) -> None:
        class _URLLike:
            def __init__(self, value: str) -> None:
                self._value = value

            def __str__(self) -> str:
                return self._value

        cases: list[tuple[str | _URLLike, str | None, str, str]] = [
            ("https://api.mistral.ai/v1", None, "mistral-5-nano", "mistral"),
            ("https://api.deepseek.com/v1", None, "deepseek-v4-flash", "deepseek"),
            ("https://api.moonshot.ai/v1", None, "kimi-k3", "moonshotai"),
            ("https://api.moonshot.cn/v1", None, "kimi-k3.1-pro", "moonshotai"),
            ("https://api.x.ai/v1", None, "grok-4.5", "xai"),
            ("https://my-resource.services.ai.azure.com/models", None, "deepseek-v3.2", "azure"),
            ("https://my-resource.openai.azure.com/openai/v1/", None, "gpt-4o", "azure"),
            ("https://api.deepinfra.com/v1/openai", None, "deepseek-r1-0528", "deepinfra"),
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
                raw_client = _MinOpenAI(
                    lambda *a, m=model, **kw: _min_response(model=m), base_url=base_url
                )
                client = ashline.wrap(
                    raw_client, provider=explicit_provider, log_path=self.log_path
                )
                client.chat.completions.create(
                    model=model, messages=[{"role": "user", "content": "hi"}]
                )

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), len(cases))
        for ev, (_, _, model, expected_provider) in zip(events, cases, strict=True):
            assert_valid_event(self, ev)
            self.assertEqual(ev["provider"], expected_provider)
            self.assertEqual(ev["model"], model)

    def test_wrap_rewraps_derived_clients_and_tracks_parse(self) -> None:
        wrapped_ant = ashline.wrap(_MinAnthropic(), log_path=self.log_path)
        self.assertFalse(hasattr(wrapped_ant, "with_options"))
        self.assertFalse(hasattr(wrapped_ant, "copy"))

        raw = _MinOpenAI()
        raw.beta = SimpleNamespace(chat=SimpleNamespace(completions=_MinCompletions(raw._handler)))
        raw.responses = _MinCompletions(
            lambda *a, **kw: SimpleNamespace(
                model="gpt-4.1-mini",
                usage=SimpleNamespace(input_tokens=80, output_tokens=20, input_tokens_details=None),
            )
        )
        client = ashline.wrap(raw, app_id="derived-app", log_path=self.log_path)
        opt_client = client.with_options(timeout=5.0)
        copy_client = client.copy()
        self.assertIsNot(opt_client, raw)
        self.assertIsNot(copy_client, raw)

        opt_client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        copy_client.chat.completions.parse(model="gpt-4.1-mini", messages=[])
        client.beta.chat.completions.parse(model="gpt-4.1-mini", messages=[])
        client.responses.parse(model="gpt-4.1-mini", input="hi")

        async def _async_chat_resp(*args, **kwargs):
            return _min_response()

        async def _async_resp_resp(*args, **kwargs):
            return SimpleNamespace(
                model="gpt-4.1-mini",
                usage=SimpleNamespace(input_tokens=60, output_tokens=15, input_tokens_details=None),
            )

        raw_async = sys.modules["openai"].AsyncOpenAI()
        raw_async.chat = SimpleNamespace(completions=_MinCompletions(_async_chat_resp))
        raw_async.beta = SimpleNamespace(
            chat=SimpleNamespace(completions=_MinCompletions(_async_chat_resp))
        )
        raw_async.responses = _MinCompletions(_async_resp_resp)
        async_client = ashline.wrap(raw_async, app_id="derived-app", log_path=self.log_path)

        async def _run_async() -> None:
            await async_client.chat.completions.parse(model="gpt-4.1-mini", messages=[])
            await async_client.beta.chat.completions.parse(model="gpt-4.1-mini", messages=[])
            await async_client.responses.parse(model="gpt-4.1-mini", input="hi")

        asyncio.run(_run_async())

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 7)
        for ev in events:
            assert_valid_event(self, ev)
            self.assertEqual(ev["app_id"], "derived-app")

    def test_record_prunes_at_most_once_per_utc_day(self) -> None:
        log_dir = Path(self._tmpdir.name) / "daily_prune"
        log_dir.mkdir(parents=True, exist_ok=True)
        os.environ["ASHLINE_LOG_PATH"] = str(log_dir)
        os.environ["ASHLINE_RETENTION_DAYS"] = "7"
        with mock.patch("ashline._exporter._DailyFileExporter._prune_expired") as prune_mock:
            ashline.record(provider="openai", model="gpt-4.1-mini", tokens_in=10, tokens_out=2)
            ashline.record(provider="openai", model="gpt-4.1-mini", tokens_in=10, tokens_out=2)
            ashline.record(provider="openai", model="gpt-4.1-mini", tokens_in=10, tokens_out=2)
        self.assertEqual(prune_mock.call_count, 1)

    def test_stream_early_close_and_async_cancel(self) -> None:
        usage_chunk = SimpleNamespace(
            model="gpt-4.1-mini",
            choices=[],
            usage=SimpleNamespace(
                prompt_tokens=30, completion_tokens=10, prompt_tokens_details=None
            ),
        )
        sync_client = ashline.wrap(
            _MinOpenAI(lambda *a, **kw: FakeSyncStream([usage_chunk, usage_chunk])),
            log_path=self.log_path,
        )
        sync_stream = sync_client.chat.completions.create(
            model="gpt-4.1-mini", stream=True, messages=[]
        )
        next(sync_stream)
        sync_stream.close()

        async def _cancel_handler(*args, **kwargs):
            return FakeAsyncStream([usage_chunk], error_after=(0, asyncio.CancelledError("stop")))

        async_raw = sys.modules["openai"].AsyncOpenAI()
        async_raw.chat = SimpleNamespace(completions=_MinCompletions(_cancel_handler))
        async_raw.responses = _MinCompletions(_cancel_handler)
        async_client = ashline.wrap(async_raw, log_path=self.log_path)

        async def _run_cancel() -> None:
            stream = await async_client.chat.completions.create(
                model="gpt-4.1-mini", stream=True, messages=[]
            )
            with self.assertRaises(asyncio.CancelledError):
                async for _ in stream:
                    pass
            await stream.aclose()

        asyncio.run(_run_cancel())

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 2)
        self.assertEqual(events[0]["outcome_status"], "success")
        self.assertEqual(events[1]["outcome_status"], "cancelled")

    def test_record_manual_event_and_context_precedence(self) -> None:
        with ashline.context(
            feature="doc-qa", team="platform", env="prod", session_id="sess_1", app_id="my-app"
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
            ashline.record(
                provider="deepseek",
                model="deepseek-v4-flash",
                tokens_in=80,
                tokens_out=20,
                log_path=self.log_path,
            )

        events = read_jsonl(self.log_path)
        self.assertEqual(len(events), 3)
        for ev in events:
            assert_valid_event(self, ev)

        self.assertEqual(events[0]["provider"], "mistral")
        self.assertEqual(events[0]["model"], "mistral-5-nano")
        self.assertEqual(events[0]["tokens_in"], 500)
        self.assertEqual(events[0]["tokens_out"], 120)
        self.assertEqual(events[0]["tokens_cached"], 200)
        self.assertEqual(events[0]["latency_ms"], 310)
        self.assertIs(events[0]["is_stream"], False)
        self.assertEqual(events[0]["feature"], "doc-qa")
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
        assert_valid_event(self, stdout_event)
        self.assertEqual(stdout_event["provider"], "mistral")

    def test_record_reasoning_metadata_is_optional_and_zero_payload(self) -> None:
        sentinel = "SCHEMA_SECRET_MUST_NEVER_BE_LOGGED_911"
        ashline.record(
            provider="openai",
            model="o4-mini",
            tokens_in=42,
            tokens_out=12,
            tokens_reasoning=8,
            reasoning_effort="high",
            uses_tools=True,
            uses_structured_output=False,
            log_path=self.log_path,
        )
        ashline.record(
            provider="openai",
            model="o4-mini",
            tokens_in=42,
            tokens_out=12,
            uses_tools=False,
            uses_structured_output=True,
            log_path=self.log_path,
        )
        events = read_jsonl(self.log_path)
        self.assertEqual(events[0]["tokens_reasoning"], 8)
        self.assertEqual(events[0]["reasoning_effort"], "high")
        self.assertIs(events[0]["uses_tools"], True)
        self.assertIs(events[0]["uses_structured_output"], False)
        self.assertNotIn("tokens_reasoning", events[1])
        for event in events:
            assert_valid_event(self, event)
        self.assertNotIn(sentinel, self.log_path.read_text(encoding="utf-8"))
        with self.assertRaises(TypeError):
            ashline.record(
                provider="openai",
                model="o4-mini",
                tokens_in=1,
                tokens_out=1,
                prompt=sentinel,
            )

        with mock.patch("ashline._record.build_exporter", side_effect=RuntimeError("boom")):
            ashline.record(
                provider="mistral",
                model="mistral-5-nano",
                tokens_in=1,
                tokens_out=1,
                log_path=self.log_path,
            )

    def test_record_rejects_unknown_and_payload_fields(self) -> None:
        for bad_kw in (
            {"prompt": "secret"},
            {"messages": [{"role": "user", "content": "secret"}]},
            {"content": "secret"},
            {"response": "secret"},
            {"unknown_field": "nope"},
        ):
            with self.subTest(bad_kw=bad_kw):
                with self.assertRaises(TypeError):
                    ashline.record(
                        provider="openai",
                        model="gpt-4.1-mini",
                        tokens_in=10,
                        tokens_out=5,
                        **bad_kw,
                    )
