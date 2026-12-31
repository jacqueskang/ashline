# Set Up GenAI Tracing for Python

Use OpenTelemetry's OpenAI or Anthropic instrumentation to generate GenAI model-call spans and get a first cost report with `ashline capture` (v0.7.0 or later). If your app already emits GenAI spans, use the [local capture quickstart](../cli/README.md#capture-local-traces) with your existing instrumentation. For production or archived traces, see the [export recipes](production-recipes.md).

## 1. Start Local Capture

Run this in one terminal and leave it running:

```bash
ashline capture
```

Ashline prints the full HTTP Protobuf traces endpoint. The default URL is `http://127.0.0.1:4318/v1/traces`.

## 2. Instrument Your Model Client

In a second terminal, set the exporter endpoint to the URL printed by Ashline. Keep the full path `/v1/traces` when you use a different port. Set the service name and keep content capture off:

```bash
export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces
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

Add this setup once at application startup. If you already have an OTel `TracerProvider`, configure its exporter with the capture endpoint for this local run.

```python
from opentelemetry import trace
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import SimpleSpanProcessor
from opentelemetry.util.genai.types import ContentCapturingMode

provider = TracerProvider()
provider.add_span_processor(
    SimpleSpanProcessor(OTLPSpanExporter())
)
trace.set_tracer_provider(provider)
```

Then instrument the provider and call the model as usual. These examples make an API call using your own provider credentials. To test both exporters without provider credentials, [run the mock calls](#verify-both-providers-without-an-api-key).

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

## 3. Print the Cost Report

Run the script in the second terminal. The script calls `shutdown()` to finish exporting spans. In a long-running app, flush or shut down the tracing pipeline at the appropriate lifecycle boundary. Then press **Ctrl+C** in the Ashline terminal to print the report.

## Optional Agent Grouping

If your model-call spans carry `gen_ai.agent.name`, start capture with Agent and model grouping:

```bash
ashline capture --by agent,model
```

Check the exported model-call span when a framework emits the name on a parent Agent span. Ashline reports calls without a name on the model-call span as `(unnamed)` in this view. They still count in the default service and model report.

## Verify Both Providers Without an API Key

Start `ashline capture` in one terminal. In the second terminal, install both tested sets above and the mock transport, then send two model calls through the real instrumentors:

```bash
python -m pip install httpx2==2.18.4
python examples/generate-otel-fixtures.py openai
python examples/generate-otel-fixtures.py anthropic
```

Run the generator commands from the repository root. They use the default capture URL. For a different port, pass `--endpoint` with the full URL printed by Ashline to both commands. Once both exit, press **Ctrl+C** in Ashline. Expect two calls. The OpenAI span has 1,200 input tokens (400 cache reads) and 160 output tokens. The Anthropic span has 2,100 input tokens (800 cache writes and 100 cache reads) and 160 output tokens. Rates in the public model pack may change.

You can also analyze the checked-in exports with the tracked price pack:

```bash
ashline analyze examples/openai-otlp.jsonl examples/anthropic-otlp.jsonl \
  --intel docs/intel/v1/models.json
```
