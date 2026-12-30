"""Send a mock provider call through the official instrumentation to an OTLP/HTTP endpoint."""

import argparse
import json

import httpx2
from anthropic import Anthropic
from openai import OpenAI
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.instrumentation.genai.anthropic import AnthropicInstrumentor
from opentelemetry.instrumentation.genai.openai import OpenAIInstrumentor
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import SpanProcessor, TracerProvider
from opentelemetry.sdk.trace.export import SimpleSpanProcessor
from opentelemetry.util.genai.types import ContentCapturingMode

PROMPT = "fixture-input-content"
COMPLETION = "fixture-output-content"


class WorkflowName(SpanProcessor):
    def __init__(self, name):
        self.name = name

    def on_start(self, span, parent_context=None):
        span.set_attribute("gen_ai.agent.name", self.name)


def stream_openai(tracer_provider):
    OpenAIInstrumentor().instrument(
        tracer_provider=tracer_provider,
        content_capturing_mode=ContentCapturingMode.NO_CONTENT,
    )
    chunk = {
        "id": "chatcmpl-ashline-fixture",
        "object": "chat.completion.chunk",
        "created": 1798632000,
        "model": "gpt-4.1",
    }
    chunks = [
        {
            **chunk,
            "choices": [
                {
                    "index": 0,
                    "delta": {"role": "assistant", "content": COMPLETION},
                    "finish_reason": None,
                }
            ],
        },
        {**chunk, "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
        {
            **chunk,
            "choices": [],
            "usage": {
                "prompt_tokens": 1200,
                "completion_tokens": 160,
                "total_tokens": 1360,
                "prompt_tokens_details": {"cached_tokens": 400},
            },
        },
    ]
    body = "".join(f"data: {json.dumps(item)}\n\n" for item in chunks) + "data: [DONE]\n\n"

    def mock_response(_request):
        return httpx2.Response(200, headers={"Content-Type": "text/event-stream"}, text=body)

    with httpx2.Client(transport=httpx2.MockTransport(mock_response)) as http_client:
        client = OpenAI(
            api_key="mock-key", base_url="https://api.openai.com/v1", http_client=http_client
        )
        with client.chat.completions.create(
            model="gpt-4.1",
            messages=[{"role": "user", "content": PROMPT}],
            stream=True,
            stream_options={"include_usage": True},
        ) as stream:
            for _chunk in stream:
                pass


def call_anthropic(tracer_provider):
    AnthropicInstrumentor().instrument(
        tracer_provider=tracer_provider,
        content_capturing_mode=ContentCapturingMode.NO_CONTENT,
    )

    def mock_response(_request):
        return httpx2.Response(
            200,
            json={
                "id": "msg_ashline_fixture",
                "type": "message",
                "role": "assistant",
                "model": "claude-sonnet-4-5",
                "content": [{"type": "text", "text": COMPLETION}],
                "stop_reason": "end_turn",
                "stop_sequence": None,
                "usage": {
                    "input_tokens": 1200,
                    "output_tokens": 160,
                    "cache_creation_input_tokens": 800,
                    "cache_read_input_tokens": 100,
                },
            },
        )

    with httpx2.Client(transport=httpx2.MockTransport(mock_response)) as http_client:
        client = Anthropic(
            api_key="mock-key",
            base_url="https://api.anthropic.com",
            http_client=http_client,
            open_telemetry=False,
        )
        client.messages.create(
            model="claude-sonnet-4-5",
            max_tokens=256,
            messages=[{"role": "user", "content": PROMPT}],
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("provider", choices=("openai", "anthropic"))
    parser.add_argument("--endpoint", default="http://127.0.0.1:4318/v1/traces")
    args = parser.parse_args()

    tracer_provider = TracerProvider(resource=Resource.create({"service.name": "support-api"}))
    name = "support-chat" if args.provider == "openai" else "refund-review"
    tracer_provider.add_span_processor(WorkflowName(name))
    tracer_provider.add_span_processor(SimpleSpanProcessor(OTLPSpanExporter(endpoint=args.endpoint)))
    try:
        if args.provider == "openai":
            stream_openai(tracer_provider)
        else:
            call_anthropic(tracer_provider)
    finally:
        tracer_provider.shutdown()


if __name__ == "__main__":
    main()
