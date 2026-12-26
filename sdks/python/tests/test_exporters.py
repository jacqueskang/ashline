"""Unit tests for pluggable exporters: stderr, custom callbacks, duck-typed emit, and otel."""

from __future__ import annotations

import io
import json
import os
import sys
import types
from types import SimpleNamespace
from typing import Any
from unittest import mock

import ashline
from _helpers import FORBIDDEN_PAYLOAD_KEYS, SDKTestCase, assert_valid_event
from ashline._exporter import _NoopExporter, build_exporter


class _FakeSpan:
    def __init__(self, name: str, start_time: int | None, attributes: dict[str, Any]) -> None:
        self.name = name
        self.start_time = start_time
        self.attributes = attributes
        self.end_time: int | None = None

    def end(self, end_time: int | None = None) -> None:
        self.end_time = end_time


class _FakeTracer:
    def __init__(self, sink: list[_FakeSpan], fail: bool = False) -> None:
        self._sink = sink
        self._fail = fail

    def start_span(
        self,
        name: str,
        *,
        start_time: int | None = None,
        attributes: dict[str, Any] | None = None,
    ) -> _FakeSpan:
        if self._fail:
            raise RuntimeError("otel start_span boom")
        span = _FakeSpan(name, start_time, dict(attributes or {}))
        self._sink.append(span)
        return span


def _make_fake_otel(sink: list[_FakeSpan], *, fail: bool = False) -> dict[str, types.ModuleType]:
    recorded_tracer_args: list[tuple[str, str | None]] = []
    tracer = _FakeTracer(sink, fail=fail)

    def get_tracer(name: str, version: str | None = None) -> _FakeTracer:
        recorded_tracer_args.append((name, version))
        return tracer

    trace_mod = types.ModuleType("opentelemetry.trace")
    trace_mod.get_tracer = get_tracer  # type: ignore[attr-defined]
    trace_mod._recorded_tracer_args = recorded_tracer_args  # type: ignore[attr-defined]

    otel_pkg = types.ModuleType("opentelemetry")
    otel_pkg.trace = trace_mod  # type: ignore[attr-defined]
    return {"opentelemetry": otel_pkg, "opentelemetry.trace": trace_mod}


def _make_openai_module() -> types.ModuleType:
    openai_mod = types.ModuleType("openai")

    class OpenAI:
        def __init__(self) -> None:
            self.chat = SimpleNamespace(completions=SimpleNamespace(create=self._create))

        def _create(self, **kwargs: Any) -> SimpleNamespace:
            return SimpleNamespace(
                model="gpt-4.1-mini",
                usage=SimpleNamespace(
                    prompt_tokens=120,
                    completion_tokens=30,
                    prompt_tokens_details=SimpleNamespace(cached_tokens=40),
                ),
            )

    openai_mod.OpenAI = OpenAI  # type: ignore[attr-defined]
    return openai_mod


class PluggableExporterTests(SDKTestCase):
    extra_modules = {"openai": _make_openai_module()}

    def test_stderr_exporter_explicit_and_env(self) -> None:
        stdout_buf = io.StringIO()
        stderr_buf = io.StringIO()
        with (
            mock.patch.object(sys, "stdout", stdout_buf),
            mock.patch.object(sys, "stderr", stderr_buf),
        ):
            ashline.record(
                provider="openai",
                model="gpt-4.1-mini",
                tokens_in=50,
                tokens_out=10,
                exporter="stderr",
            )
            os.environ["ASHLINE_EXPORTER"] = "stderr"
            client = ashline.wrap(sys.modules["openai"].OpenAI(), app_id="svc-a")
            with ashline.context(feature="triage"):
                client.chat.completions.create(model="gpt-4.1-mini", messages=[])

        self.assertEqual(stdout_buf.getvalue(), "")
        lines = [ln for ln in stderr_buf.getvalue().splitlines() if ln.strip()]
        self.assertEqual(len(lines), 2)
        for ln in lines:
            ev = json.loads(ln)
            assert_valid_event(self, ev)
            self.assertEqual(ev["ashline"], "event.v1")

    def test_callback_exporter_and_fail_open(self) -> None:
        seen: list[dict[str, Any]] = []
        client = ashline.wrap(
            sys.modules["openai"].OpenAI(),
            app_id="cb-app",
            exporter=seen.append,
        )
        with ashline.context(feature="cb-feat"):
            client.chat.completions.create(model="gpt-4.1-mini", messages=[])
        ashline.record(
            provider="mistral",
            model="mistral-5-nano",
            tokens_in=10,
            tokens_out=5,
            exporter=seen.append,
        )
        self.assertEqual(len(seen), 2)
        for ev in seen:
            assert_valid_event(self, ev)
            self.assertEqual(ev["ashline"], "event.v1")
        self.assertEqual(seen[0]["feature"], "cb-feat")
        self.assertEqual(seen[1]["provider"], "mistral")

        # Raising callback must fail open without breaking host call.
        def boom(_ev: dict[str, Any]) -> None:
            raise RuntimeError("sink down")

        resilient = ashline.wrap(sys.modules["openai"].OpenAI(), exporter=boom)
        resp = resilient.chat.completions.create(model="gpt-4.1-mini", messages=[])
        self.assertEqual(resp.model, "gpt-4.1-mini")

    def test_duck_typed_emit_object(self) -> None:
        class CustomSink:
            def __init__(self) -> None:
                self.events: list[dict[str, Any]] = []

            def emit(self, event: dict[str, Any]) -> None:
                self.events.append(event)

        sink = CustomSink()
        ashline.record(
            provider="openai",
            model="gpt-4.1-mini",
            tokens_in=10,
            tokens_out=2,
            exporter=sink,
        )
        self.assertEqual(len(sink.events), 1)
        assert_valid_event(self, sink.events[0])

    def test_otel_exporter_missing_dependency_fails_open(self) -> None:
        with mock.patch.dict(
            sys.modules, {"opentelemetry": None, "opentelemetry.trace": None}, clear=False
        ):
            with self.assertLogs("ashline", level="WARNING") as cm:
                client = ashline.wrap(sys.modules["openai"].OpenAI(), exporter="otel")
            self.assertTrue(any("opentelemetry-api" in msg for msg in cm.output))
            resp = client.chat.completions.create(model="gpt-4.1-mini", messages=[])
            self.assertEqual(resp.model, "gpt-4.1-mini")

    def test_otel_exporter_emits_whitelisted_span_and_env(self) -> None:
        spans: list[_FakeSpan] = []
        fake_otel = _make_fake_otel(spans)
        with mock.patch.dict(sys.modules, fake_otel, clear=False):
            os.environ["ASHLINE_EXPORTER"] = "otel"
            client = ashline.wrap(
                sys.modules["openai"].OpenAI(),
                app_id="billing-api",
                team="finops",
                env="prod",
            )
            with ashline.context(feature="invoice-qa", session_id="sess-1"):
                client.chat.completions.create(
                    model="gpt-4.1-mini",
                    messages=[{"role": "user", "content": "SECRET_PROMPT"}],
                )

            ashline.record(
                provider="anthropic",
                model="claude-sonnet-4-5",
                tokens_in=1000,
                tokens_out=200,
                tokens_cached=400,
                tokens_cache_write=150,
                tokens_reasoning=120,
                reasoning_effort="high",
                uses_tools=True,
                uses_structured_output=False,
                latency_ms=250,
                status_code=200,
                retry_count=1,
                is_stream=False,
                exporter="otel",
            )

        self.assertEqual(len(spans), 2)
        trace_mod = fake_otel["opentelemetry.trace"]
        self.assertEqual(
            trace_mod._recorded_tracer_args[0],  # type: ignore[attr-defined]
            ("ashline", ashline.__version__),
        )

        s0 = spans[0]
        self.assertEqual(s0.name, "ashline.llm.call")
        self.assertIsNotNone(s0.start_time)
        self.assertIsNotNone(s0.end_time)
        assert s0.start_time is not None and s0.end_time is not None
        self.assertLessEqual(s0.start_time, s0.end_time)
        self.assertEqual(s0.attributes["ashline.marker"], "event.v1")
        self.assertEqual(s0.attributes["ashline.app_id"], "billing-api")
        self.assertEqual(s0.attributes["gen_ai.provider.name"], "openai")
        self.assertEqual(s0.attributes["gen_ai.response.model"], "gpt-4.1-mini")
        self.assertEqual(s0.attributes["gen_ai.usage.input_tokens"], 120)
        self.assertEqual(s0.attributes["gen_ai.usage.output_tokens"], 30)
        self.assertEqual(s0.attributes["gen_ai.usage.cache_read.input_tokens"], 40)
        self.assertEqual(s0.attributes["ashline.feature"], "invoice-qa")
        self.assertEqual(s0.attributes["ashline.team"], "finops")
        self.assertEqual(s0.attributes["ashline.env"], "prod")
        self.assertEqual(s0.attributes["ashline.session_id"], "sess-1")
        self.assertNotIn("SECRET_PROMPT", json.dumps(s0.attributes))
        self.assertEqual(FORBIDDEN_PAYLOAD_KEYS.intersection(s0.attributes.keys()), set())

        s1 = spans[1]
        self.assertEqual(s1.attributes["gen_ai.usage.cache_creation.input_tokens"], 150)
        self.assertEqual(s1.attributes["gen_ai.usage.reasoning_tokens"], 120)
        self.assertEqual(s1.attributes["gen_ai.request.reasoning_effort"], "high")
        self.assertIs(s1.attributes["ashline.uses_tools"], True)
        self.assertIs(s1.attributes["ashline.uses_structured_output"], False)
        self.assertEqual(s1.attributes["ashline.latency_ms"], 250)
        self.assertEqual(s1.attributes["ashline.status_code"], 200)
        self.assertEqual(s1.attributes["ashline.retry_count"], 1)
        self.assertIs(s1.attributes["ashline.is_stream"], False)
        assert s1.start_time is not None and s1.end_time is not None
        self.assertEqual(s1.end_time - s1.start_time, 250 * 1_000_000)

        # Failing tracer must fail open.
        failing_otel = _make_fake_otel([], fail=True)
        with mock.patch.dict(sys.modules, failing_otel, clear=False):
            client2 = ashline.wrap(sys.modules["openai"].OpenAI(), exporter="otel")
            resp = client2.chat.completions.create(model="gpt-4.1-mini", messages=[])
            self.assertEqual(resp.model, "gpt-4.1-mini")

    def test_invalid_exporter_falls_back_to_noop(self) -> None:
        with self.assertLogs("ashline", level="WARNING"):
            exp = build_exporter("unknown-sink")
        self.assertIsInstance(exp, _NoopExporter)
        with self.assertLogs("ashline", level="WARNING"):
            exp2 = build_exporter(12345)
        self.assertIsInstance(exp2, _NoopExporter)
