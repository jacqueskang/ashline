# Production OpenTelemetry GenAI Recipes

Ashline works alongside your existing OpenTelemetry Collector with zero changes to your application code. Choose either continuous **Prometheus metrics** (recommended for Kubernetes) or offline **JSONL archive analysis** (zero daemon). For local development, see the [Local & Dev guide](https://jacqueskang.github.io/ashline/local/) or [framework-recipes.md](framework-recipes.md).

## Option 1 · Kubernetes Stateless Exporter (`ashline serve`, Recommended)

Run one lightweight, database-free `ashline serve` Deployment (~50MB RAM) outside your official `otel-collector`. Fork `gen_ai.*` traces **before sampling** so your primary backend keeps 5–10% sampling while Ashline prices 100% of GenAI calls into Prometheus & Grafana.

```yaml
# Add to your existing official otel-collector config (pre-sampling)
exporters:
  otlphttp/ashline:
    traces_endpoint: http://ashline.observability.svc.cluster.local:4318/v1/traces
    compression: gzip
service:
  pipelines:
    traces/ashline:
      receivers: [otlp]
      processors: [filter/genai_only, batch]
      exporters: [otlphttp/ashline]
```

Deploy the exporter and import the dashboard:

- Kubernetes manifest: [`examples/k8s/ashline-exporter.yaml`](../examples/k8s/ashline-exporter.yaml)
- Grafana dashboard JSON: [`examples/grafana/ashline-dashboard.json`](../examples/grafana/ashline-dashboard.json)
- Container image (`linux/amd64` + `linux/arm64`): `ghcr.io/jacqueskang/ashline:latest` (run locally with `docker run --rm -p 4318:4318 -p 9090:9090 ghcr.io/jacqueskang/ashline:latest`)
- Container image build: [`Dockerfile`](../Dockerfile)

Ashline exposes only `/metrics` and `/healthz` on `:9090` (no DB, no query API, no custom web UI). Raw spans are priced and discarded immediately; historical retention lives in Prometheus/VictoriaMetrics.

- **Metering side-tap, not a tracing backend:** `ashline serve` never stores raw spans and does not replace Jaeger, Tempo, or Datadog. You can stop or remove it at any time without affecting your main telemetry pipeline.
- **Estimates, not guaranteed savings:** `ashline_recommendation_monthly_savings_usd` is estimated from public rates and rolling-window observed usage. Always validate output quality on representative samples before switching or downgrading models.
- **Cardinality hygiene:** Keep labels (`service`, `agent`, `model`, `provider`) low-cardinality — never put dynamic IDs (`user_id`, `session_id`, `request_id`) into `gen_ai.agent.name`. Tune `--max-series` (default `5000`) and alert on `ashline_series_overflow_total > 0`.

## Option 2 · Azure App Service + Application Insights

Keep `AzureMonitorTraceExporter` untouched and add a second standard `OTLPSpanExporter` pointing to `ashline serve` running either as an App Service Linux Sidecar (`http://127.0.0.1:4318/v1/traces`) or a single shared Azure Container App in the same VNet. Scrape `:9090/metrics` with Azure Monitor Managed Prometheus and view in Azure Managed Grafana.

## Option 3 · Offline Archive Analysis (`ashline analyze`)

Ashline reads local OTLP JSON trace exports and estimates the cost of observed model calls. Start with your existing export or produce one with the OpenTelemetry Collector.

## Check an Export

Each line should be one complete OTLP object containing `resourceSpans`. Collector JSON file exports use this layout. For a single pretty-printed OTLP export, compact it with `jq -c . traces.json | ashline analyze -`.

A priceable span needs a GenAI provider, model, and valid input and output token counts. When present, cache and reasoning token details are subsets of those totals. Ashline reads the response model first and falls back to the requested model. See the [GenAI inference conventions](https://github.com/open-telemetry/semantic-conventions-genai/blob/v0.1.0/docs/gen-ai/client-inference.md).

```bash
ashline analyze examples/genai-otlp.jsonl --by agent,model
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
ashline analyze ./otel-traces.jsonl
ashline analyze ./otel-traces.jsonl --by agent,model
ashline analyze ./otel-traces.jsonl --format focus > costs.focus.csv
```

## Analyze Usage With Metadata on Parent Spans

When an instrumentation library puts GenAI token counts on a child span, Ashline automatically looks for missing model and provider metadata on its ancestors. It follows parent span IDs within the same trace and service across OTLP batches and files. It reads standard GenAI model and provider attributes and accepts the common `model` attribute as a model name in this mode. Pass the whole archive directory so related spans can be found across rotated files. Date filters apply to usage timestamps. Ashline still reads the selected files to look up parent spans. An untyped child with no model of its own is skipped when an ancestor already accounts for the same provider, model, and input and output token counts.

```bash
ashline analyze ./traces/
```

If the producer omits the provider entirely, use `--provider-fallback` to supply the provider for otherwise unattributed calls. For a project that always uses the same provider, set `provider_fallback = "azure"` in `ashline.toml`. The CLI flag overrides this setting. Use separate inputs when different providers need different fallback values.

```bash
ashline analyze ./traces/ --provider-fallback azure
```

## Analyze an Existing Archive

Export or download trace objects from your existing pipeline to a local directory. The CLI can scan that directory recursively and read gzip files. Pass a time window to bound an analysis:

```bash
ashline analyze ./trace-archive/ --since 7d
gzip -dc ./otel-traces.jsonl.gz | ashline analyze - --format json
```

Ashline deduplicates repeated exports of the same span by trace ID and span ID. Two producers can create different spans for the same model call, so configure a single instrumentation path for the calls you want to count.

## Attribution and Coverage

- **Service:** Set the standard Resource attribute `service.name`, for example with `OTEL_SERVICE_NAME=support-api` when your SDK reads OTel environment settings. Ashline groups that value under `app_id`.
- **Agent or workflow:** `--by agent,model` reads `gen_ai.agent.name` on each model-call span. Calls with a name only on a parent span appear as `(unnamed)` in the agent report and still contribute to the service total.
- **Environment:** `--by env,app_id,model` reads the Resource's `deployment.environment.name`.
- **Sampling:** For request-level cost coverage, keep the model calls you intend to count unsampled. The report reflects the observed spans and available token usage. See [OTel sampling](https://opentelemetry.io/docs/concepts/sampling/).
- **Troubleshooting:** If the report has no priceable calls, check that the export contains `resourceSpans`, represents individual GenAI model calls, and has provider, model, input, and output token attributes. OTLP metric and log exports and OpenInference-only `llm.*` spans need a suitable GenAI span producer or upstream field mapping.

## Historical Ashline Events

[Ashline v0.5.1](https://github.com/jacqueskang/ashline/releases/tag/v0.5.1) reads legacy Ashline SDK JSONL and marked OTLP records. Export standard GenAI model-call spans for current releases.
