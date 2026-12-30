# Set Up GenAI Tracing for Python

Use the OpenTelemetry project's OpenAI or Anthropic instrumentation to generate model-call spans. If your application already emits GenAI spans, follow the [export recipes](production-recipes.md) and keep your existing instrumentation.

## 1. Start a Local Export

Start Collector Contrib with the [local file configuration](production-recipes.md#export-locally-with-collector-contrib). The examples below send spans to `http://127.0.0.1:4318/v1/traces`. Set the Resource name and keep content capture off:

```bash
export OTEL_SERVICE_NAME=python-demo
export OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT=no_content
```

Create a Python 3.11+ virtual environment. For OpenAI, or for Anthropic with the standalone OTel instrumentor, install the corresponding tested set:

```bash
python3 -m venv .venv
source .venv/bin/activate

# OpenAI
python -m pip install openai==3.76.1 opentelemetry-sdk==1.46.2 \
  opentelemetry-exporter-otlp-proto-http==1.46.2 \
  opentelemetry-instrumentation-genai-openai==1.4b0

# Anthropic
python -m pip install anthropic==2.25.0 opentelemetry-sdk==1.46.2 \
  opentelemetry-exporter-otlp-proto-http==1.46.2 \
  opentelemetry-instrumentation-genai-anthropic==1.4b0
```

Use one producer per model call. Anthropic SDK 2.x enables its own tracing by default. If you already use that tracing, export its model-call spans directly and leave the standalone Anthropic instrumentation disabled. See the [Anthropic instrumentation documentation](https://github.com/open-telemetry/opentelemetry-python-genai/tree/main/instrumentation/opentelemetry-instrumentation-genai-anthropic).

## 2. Instrument Your Model Client

Add this setup once at application startup. If you already have an OTel `TracerProvider`, use it and its existing exporter.

```python
from opentelemetry import trace
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import SimpleSpanProcessor
from opentelemetry.util.genai.types import ContentCapturingMode

provider = TracerProvider()
provider.add_span_processor(
    SimpleSpanProcessor(OTLPSpanExporter(endpoint="http://127.0.0.1:4318/v1/traces"))
)
trace.set_tracer_provider(provider)
```

Then instrument the provider and call the model as usual. These examples make an API call using your own provider credentials. For a local test without provider credentials, [replay the checked-in OpenAI and Anthropic exports](#verify-both-providers-without-an-api-key) or regenerate them through the real instrumentors and your local Collector.

### OpenAI

```python
from openai import OpenAI
from opentelemetry.instrumentation.genai.openai import OpenAIInstrumentor

OpenAIInstrumentor().instrument(content_capturing_mode=ContentCapturingMode.NO_CONTENT)
client = OpenAI()
client.chat.completions.create(
    model="gpt-4.1-mini",
    messages=[{"role": "user", "content": "Reply with one word."}],
)
provider.shutdown()
```

### Anthropic

```python
from anthropic import Anthropic
from opentelemetry.instrumentation.genai.anthropic import AnthropicInstrumentor

AnthropicInstrumentor().instrument(content_capturing_mode=ContentCapturingMode.NO_CONTENT)
client = Anthropic(open_telemetry=False)
client.messages.create(
    model="claude-haiku-4-5",
    max_tokens=16,
    messages=[{"role": "user", "content": "Reply with one word."}],
)
provider.shutdown()
```

Call `shutdown()` at the end of a short script. In a long-running app, shut down or flush the tracing pipeline at the appropriate lifecycle boundary. Let the Collector flush the file, then run:

```bash
ashline analyze ./otel-traces.jsonl --offline
```

## Optional Business Attribution

Ashline reads `gen_ai.agent.name` when it appears on a model-call span. If you need a business label independent of the agent name, set a fixed value in local OTel Context and copy it onto spans within that context. Register this processor on the existing `provider` before making model calls:

```python
from contextlib import contextmanager

from opentelemetry import context
from opentelemetry.sdk.trace import SpanProcessor

feature_key = context.create_key("app.feature")


class FeatureSpanProcessor(SpanProcessor):
    def on_start(self, span, parent_context=None):
        feature = context.get_value(feature_key, parent_context)
        if feature is not None:
            span.set_attribute("app.feature", feature)


@contextmanager
def business_feature(name):
    token = context.attach(context.set_value(feature_key, name))
    try:
        yield
    finally:
        context.detach(token)


provider.add_span_processor(FeatureSpanProcessor())

with business_feature("refund-review"):
    # Make your model call here. Consume a streaming response inside this block.
    pass
```

Choose stable names such as `refund-review` without user identifiers or payload text. The processor copies the value onto spans created in the active context. Verify the value is present on a model-call span if your framework dispatches work into a separate context or worker.

```bash
ashline analyze ./otel-traces.jsonl --offline --by feature,model \
  --otel-feature-attr app.feature
```

## Verify Both Providers Without an API Key

Replay the traces checked into this repository with the tracked price pack:

```bash
ashline analyze examples/openai-otlp.jsonl examples/anthropic-otlp.jsonl \
  --intel docs/intel/v1/models.json
```

Expect two calls. The OpenAI span has 1,200 input tokens (400 cache reads) and 160 output tokens. The Anthropic span has 2,100 input tokens (800 cache writes and 100 cache reads) and 160 output tokens. Rates in the public model pack may change.

To regenerate these traces, install both tested sets above and the mock transport, then run the [fixture generator](../examples/generate-otel-fixtures.py) against a fresh local Collector file:

```bash
python -m pip install httpx2==2.18.4
python examples/generate-otel-fixtures.py openai --endpoint http://127.0.0.1:4318/v1/traces
python examples/generate-otel-fixtures.py anthropic --endpoint http://127.0.0.1:4318/v1/traces
ashline analyze ./otel-traces.jsonl --offline
```

The generator uses fixed mock API responses. The pinned recipes were exercised with Collector Contrib v0.167.0.
