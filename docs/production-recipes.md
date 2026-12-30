# Production Deployment Recipes

Ashline keeps production ingestion boring: **zero new resident services, zero proxy hops, zero payload capture**. Your apps emit metadata-only events over `stdout`/`stderr` (or your existing OpenTelemetry provider), your existing log/telemetry pipeline archives them to object storage, and the `ashline` Go CLI runs on demand to attribute spend, deduplicate retries, and export FinOps FOCUS 1.5 CSV.

Every event emitted by the Python SDK carries the unambiguous marker `"ashline":"event.v1"` (or `scope.name == "ashline"` / `ashline.marker == "event.v1"` for OpenTelemetry), so routing filters stay trivial.

---

## 1. Kubernetes (`ASHLINE_EXPORTER=stdout` + Fluent Bit → S3 / R2 / GCS)

### App configuration

```yaml
env:
  - name: ASHLINE_EXPORTER
    value: "stdout"
  - name: ASHLINE_APP_ID
    value: "support-bot"
  - name: ASHLINE_ENV
    value: "prod"
```

### Option A: Quick analysis directly via `kubectl` (no object storage)

For live or recent spend across currently running pods (zero extra infra):

```bash
kubectl logs -l app=support-bot --since=24h --max-log-requests=20 \
  | grep -F '"ashline":"event.v1"' \
  | ashline analyze - --by app_id,feature
```

> Filtering upstream on `"ashline":"event.v1"` keeps piped volume tiny and makes the routing contract explicit. As a fallback, `ashline analyze` also safely ignores non-Ashline lines and strips optional `--timestamps` prefixes automatically. `--max-log-requests=20` raises `kubectl`'s default 5-pod limit. Because `kubectl logs` only retains logs for living pods (not terminated pods from earlier rollouts), use Option B below for full 30-day billing windows.

### Option B: 30-day archive across rollouts & restarts (Fluent Bit → S3 / R2 / GCS)

Route only Ashline lines to a dedicated object-storage prefix with daily partitioning:

```ini
[FILTER]
    Name   grep
    Match  kube.*
    Regex  log "ashline":"event\.v1"

[OUTPUT]
    Name              s3
    Match             kube.*
    bucket            your-org-logs
    region            us-east-1
    s3_key_format     /ashline/%Y/%m/%d/$UUID.gz
    compression       gzip
    upload_timeout    5m
    total_file_size   50M
```

### Analyze a 30-day billing window

```bash
aws s3 sync s3://your-org-logs/ashline/ ./prod-logs/
ashline analyze ./prod-logs/ --since 2026-12-01 --until 2027-01-01 --by app_id,feature
ashline analyze ./prod-logs/ --since 2026-12-01 --until 2027-01-01 --format focus > dec-2026.focus.csv
```

> The CLI automatically walks nested directories, detects gzip by magic bytes (even without `.gz`), unwraps K8s CRI / Docker envelopes, ignores ordinary app logs, deduplicates by `event_id`, and keeps a +1 day pruning buffer for cross-midnight log flushes.

---

## 2. AWS Lambda (`stdout` + CloudWatch Subscription → Firehose → S3)

### App configuration

```bash
ASHLINE_EXPORTER=stdout
ASHLINE_APP_ID=invoice-worker
ASHLINE_ENV=prod
```

Because `stdout` flushes synchronously before the Lambda invocation returns, Ashline events are **immune to container freeze and `SIGKILL`**.

### CloudWatch Logs subscription filter

Use the JSON metric/subscription filter pattern:

```text
{ $.ashline = "event.v1" }
```

Point the subscription to a Kinesis Data Firehose delivery stream writing gzip-compressed objects to `s3://your-org-logs/ashline-lambda/YYYY/MM/DD/`.

### Analyze locally

```bash
aws s3 sync s3://your-org-logs/ashline-lambda/ ./lambda-logs/
ashline analyze ./lambda-logs/ --since 30d --by app_id,feature
```

> Firehose's extensionless gzip files, CloudWatch `DATA_MESSAGE` batch wrappers, and concatenated `{...}{...}` JSON payloads are all unwrapped automatically.

---

## 3. GCP Cloud Run (`stdout` + Cloud Logging Sink → GCS)

### App configuration

```bash
ASHLINE_EXPORTER=stdout
ASHLINE_APP_ID=doc-assistant
ASHLINE_ENV=prod
```

### Create a dedicated Log Router sink to Cloud Storage

```bash
gcloud logging sinks create ashline-events \
  storage.googleapis.com/your-org-ashline-logs \
  --log-filter='jsonPayload.ashline="event.v1"'
```

### Analyze locally

```bash
gcloud storage rsync -r gs://your-org-ashline-logs/ ./gcp-logs/
ashline analyze ./gcp-logs/ --since 30d --by app_id,env,feature
```

> Both `jsonPayload` objects and `textPayload` strings emitted by Cloud Logging are handled natively while keeping strict Draft 2020-12 zero-payload validation.

---

## 4. Azure App Service (`stdout` + Log Analytics KQL or Blob Storage)

### App Settings

```bash
ASHLINE_EXPORTER=stdout
ASHLINE_APP_ID=support-bot
ASHLINE_ENV=prod
```

### Option A (Recommended): Server-side KQL filter via Log Analytics (zero Blob Storage)

Filter on `"ashline":"event.v1"` server-side in Azure Log Analytics and pipe only Ashline lines directly into the CLI:

```bash
az monitor log-analytics query -w <workspace-id> --timespan P30D \
  --analytics-query 'AppServiceConsoleLogs | where ResultDescription contains "\"ashline\":\"event.v1\"" | project ResultDescription' \
  -o tsv | ashline analyze - --by app_id,feature
```

> Server-side KQL avoids downloading full console log archives. The same pattern works for Azure Container Apps by switching the table/column to `ContainerAppConsoleLogs`.

### Option B: High-volume 30-day archive via Diagnostic Settings → Blob Storage

In **App Service → Monitoring → Diagnostic settings**, route **`AppServiceConsoleLogs`** to an **Azure Storage Account** (Blob Storage). The same pattern works for Azure Container Apps (`ContainerAppConsoleLogs`) or Application Insights diagnostic exports.

```bash
az storage blob download-batch -d ./azure-logs \
  -s insights-logs-appserviceconsolelogs --account-name yourstorageacct
ashline analyze ./azure-logs/ --since 30d --by app_id,feature
```

> Azure Diagnostic Settings does not support row-level text filtering before writing to Blob Storage. For very high volumes (e.g. exceeding KQL's 30,000-row query limit), archive to Blob Storage and let `ashline` stream-unwrap Azure envelopes (`resultDescription`, `ResultDescription`, `Message`, and `properties.Log`) while ignoring non-Ashline lines and preserving strict zero-payload validation.

---

## 5. Existing OpenTelemetry Pipeline (`ASHLINE_EXPORTER=otel` + OTel Collector)

If your service already configures an OpenTelemetry `TracerProvider` (with `opentelemetry-api` installed), Ashline can reuse it directly without adding mandatory dependencies or background threads.

### App configuration

```bash
pip install "ashline[otel]"   # installs opentelemetry-api>=1.20
ASHLINE_EXPORTER=otel
ASHLINE_APP_ID=billing-api
```

Ashline emits a flat, zero-payload span (`scope.name = "ashline"`, `ashline.marker = "event.v1"`) carrying standard `gen_ai.*` token/model attributes and `ashline.*` attribution tags.

> **Important (Sampling warning):** Do **not** apply head-based trace sampling (e.g., 1% or 10%) to Ashline spans if you want accurate cost totals. Route `scope.name == "ashline"` through an unsampled pipeline in your Collector (or use `ASHLINE_EXPORTER=stdout` for exact 100% accounting).

### OTel Collector `filter` processor + `file` exporter (no S3 required)

```yaml
processors:
  filter/ashline:
    error_mode: ignore
    traces:
      span:
        - 'instrumentation_scope.name != "ashline" and attributes["ashline.marker"] != "event.v1"'
  batch: {}

exporters:
  file/ashline:
    path: /var/log/otel/ashline.json
    rotation:
      max_megabytes: 50
      max_days: 30

service:
  pipelines:
    traces/ashline:
      receivers: [otlp]
      processors: [filter/ashline, batch]
      exporters: [file/ashline]
```

> The `filter/ashline` processor drops every non-Ashline span upstream before writing OTLP JSON to disk (in OTel Collector's `filterprocessor`, matching conditions specify telemetry to **drop**). For multi-node Collector deployments, swap `file/ashline` for the `awss3`, `googlecloudstorage`, or Azure Blob exporter (with `marshaler: otlp_json`) while keeping the exact same `filter/ashline` processor.

### Analyze exported OTLP JSON

```bash
ashline analyze /var/log/otel/ --since 30d --by app_id,feature
ashline analyze /var/log/otel/ --since 30d --format focus > costs.focus.csv
```

> Ashline CLI reads `resourceSpans` and `resourceLogs` strictly for `scope.name == "ashline"` or `ashline.marker == "event.v1"` (plus `filelog`-wrapped `event.v1` JSON bodies). HTTP, DB, and unrelated spans are silently ignored, and any forbidden payload attributes are rejected.

### Zero-SDK scanning of standard `gen_ai.*` OTel exports (`--otel-genai`)

Use Ashline v0.5.0 or newer. The CLI reads newline-delimited OTLP JSON from any language when the spans carry `gen_ai.*` attributes for provider, model, and token usage. Exporters using only OpenInference `llm.*` attributes need to map them to the recognized fields before analysis.

Try the [sample OTLP export](../examples/genai-otlp.jsonl) from the repository root:

```bash
ashline analyze examples/genai-otlp.jsonl --offline --otel-genai \
  --otel-feature-attr app.feature --by feature,model
```

The report should show one priced `gpt-4.1` call under `support-triage`.

For your own spans, this minimal OpenTelemetry Collector Contrib configuration receives OTLP on loopback and writes trace batches as newline-delimited JSON. Merge the file exporter into your existing traces pipeline when you already have a Collector. Use a local path with write access, and apply your existing content filters before writing any telemetry to disk.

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
    path: /var/log/otel/otel-traces.json
    format: json

service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [file/genai]
```

Point your OTLP exporter at the corresponding receiver endpoint, then analyze the file:

```bash
# Scan standard gen_ai.* OTLP JSON exports (supports .gz and directories)
ashline analyze /var/log/otel/otel-traces.json --otel-genai --by app_id,model

# Map your own span attribute to feature (defaults: ashline.feature → gen_ai.agent.name → traceloop.workflow.name)
ashline analyze /var/log/otel/otel-traces.json --otel-genai --otel-feature-attr app.feature --by feature,model

# Export FinOps FOCUS 1.5 CSV directly
ashline analyze /var/log/otel/otel-traces.json --otel-genai --format focus > costs.focus.csv
```

The report uses `(unattributed)` for calls without a feature label. If the report shows zero calls, check that each OTLP batch is on one line and contains provider, model, and token attributes listed below.

How `--otel-genai` stays safe and accurate:
- **Opt-in to prevent double counting**: disabled by default; if an input contains both Ashline-marked spans and generic `gen_ai.*` spans, the CLI prints a notice to `stderr`.
- **Zero-payload in read-only mode**: prompt/completion/messages attributes (and span events) are ignored in memory and never stored, printed, or exported.
- **New & legacy conventions**: accepts both `gen_ai.provider.name` / `gen_ai.response.model` / `gen_ai.usage.input_tokens` and legacy `gen_ai.system` / `gen_ai.request.model` / `gen_ai.usage.prompt_tokens`, normalizing providers (`gcp.vertex_ai` → `vertex`, `aws.bedrock` → `bedrock`, `azure.ai.openai` → `azure`, `google_genai` → `google`).
- **Leaf LLM spans only**: skips wrapper spans (`execute_tool`, `invoke_agent`, `workflow`, `chain`, `task`, or spans without token counts) and maps `span.status.code == ERROR`, `error.type`, and `http.response.status_code` so `ASH107` reliability checks work out of the box.

---

## Custom Destinations (Python Hook)

For Kafka, ClickHouse, internal buses, or custom formats, pass any callable (or object with `.emit(event_dict)`):

```python
import ashline

client = ashline.wrap(
    OpenAI(),
    app_id="support-bot",
    exporter=lambda event: my_queue.publish(event),
)
```

Exporter exceptions are always caught and logged at `DEBUG` level (fail-open), so sink outages never break your LLM calls.
