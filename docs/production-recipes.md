# Analyze OpenTelemetry GenAI Traces

Ashline reads local OTLP JSON trace exports and estimates the cost of observed model calls. Start with your existing export or produce one with the OpenTelemetry Collector. For a Python application without instrumentation, follow the [OpenAI and Anthropic recipes](framework-recipes.md).

## Check an Export

Each line should be one complete OTLP object containing `resourceSpans`. Collector JSON file exports use this layout. For a single pretty-printed OTLP export, compact it with `jq -c . traces.json | ashline analyze - --offline`.

A priceable span needs a GenAI provider, model, and valid input and output token counts. When present, cache and reasoning token details are subsets of those totals. Ashline reads the response model first and falls back to the requested model. See the [GenAI inference conventions](https://github.com/open-telemetry/semantic-conventions-genai/blob/v0.1.0/docs/gen-ai/client-inference.md).

```bash
ashline analyze examples/genai-otlp.jsonl --offline --by feature,model
```

The quick sample contains one priced `gpt-4.1` call for the `support-triage` workflow. The [demo archive](../examples/demo-otlp.jsonl) also exercises grouping and savings rules.

## Export Locally With Collector Contrib

Use the [Collector Contrib distribution](https://github.com/open-telemetry/opentelemetry-collector-releases/releases) for the [file exporter](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/exporter/fileexporter). Save this configuration as `collector.yaml` and start it with `otelcol-contrib --config ./collector.yaml`. Run it from a writable directory.

```yaml
receivers:
  otlp:
    protocols:
      grpc:
        endpoint: 127.0.0.1:4317
      http:
        endpoint: 127.0.0.1:4318

exporters:
  file/genai:
    path: ./otel-traces.jsonl
    format: json

service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [file/genai]
```

For a local HTTP exporter, use the traces endpoint `http://127.0.0.1:4318/v1/traces`. Configure one model-level producer for each call. In an existing Collector deployment, reuse your receivers and processors, and add the file exporter to the relevant traces pipeline. Apply content filters before writing files if the upstream instrumentation already captures message content.

Wait for the SDK and Collector exporters to flush, then run:

```bash
ashline analyze ./otel-traces.jsonl --offline
ashline analyze ./otel-traces.jsonl --offline --by feature,model
ashline analyze ./otel-traces.jsonl --offline --format focus > costs.focus.csv
```

## Analyze an Existing Archive

Export or download trace objects from your existing pipeline to a local directory. The CLI can scan that directory recursively and read gzip files. Pass a time window to bound an analysis:

```bash
ashline analyze ./trace-archive/ --since 7d --offline
gzip -dc ./otel-traces.jsonl.gz | ashline analyze - --offline --format json
```

Ashline deduplicates repeated exports of the same span by trace ID and span ID. Two producers can create different spans for the same model call, so configure a single instrumentation path for the calls you want to count.

## Attribution and Coverage

- **Service:** Set the standard Resource attribute `service.name`, for example with `OTEL_SERVICE_NAME=support-api` when your SDK reads OTel environment settings. Ashline groups that value under `app_id`.
- **Agent or workflow:** `--by feature,model` reads `gen_ai.agent.name` on each model-call span. A name available only on a parent span yields `(unattributed)` for the feature group, while the call still contributes to the service total.
- **Explicit business label:** If your model-call spans carry a stable attribute such as `app.feature`, run `ashline analyze ./otel-traces.jsonl --by feature,model --otel-feature-attr app.feature` or set `otel_feature_attr = "app.feature"` in `ashline.toml`.
- **Sampling:** For request-level cost coverage, keep the model calls you intend to count unsampled. The report reflects the observed spans and available token usage. See [OTel sampling](https://opentelemetry.io/docs/concepts/sampling/).
- **Troubleshooting:** If the report has no priceable calls, check that the export contains `resourceSpans`, represents individual GenAI model calls, and has provider, model, input, and output token attributes. OTLP metric and log exports and OpenInference-only `llm.*` spans need a suitable GenAI span producer or upstream field mapping.

## Historical Ashline Events

[Ashline v0.5.1](https://github.com/jacqueskang/ashline/releases/tag/v0.5.1) reads legacy Ashline SDK JSONL and marked OTLP records. Export standard GenAI model-call spans for current releases.
