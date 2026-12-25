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

### Fluent Bit filter & S3 output (excerpt)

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

## 4. Existing OpenTelemetry Pipeline (`ASHLINE_EXPORTER=otel` + OTel Collector)

If your service already configures an OpenTelemetry `TracerProvider` (with `opentelemetry-api` installed), Ashline can reuse it directly without adding mandatory dependencies or background threads.

### App configuration

```bash
pip install "ashline[otel]"   # installs opentelemetry-api>=1.20
ASHLINE_EXPORTER=otel
ASHLINE_APP_ID=billing-api
```

Ashline emits a flat, zero-payload span (`scope.name = "ashline"`, `ashline.marker = "event.v1"`) carrying standard `gen_ai.*` token/model attributes and `ashline.*` attribution tags.

> **Important (Sampling warning):** Do **not** apply head-based trace sampling (e.g., 1% or 10%) to Ashline spans if you want accurate cost totals. Route `scope.name == "ashline"` through an unsampled pipeline in your Collector (or use `ASHLINE_EXPORTER=stdout` for exact 100% accounting).

### OTel Collector `file` / `awss3` exporter (excerpt)

```yaml
exporters:
  awss3/ashline:
    s3uploader:
      region: us-east-1
      s3_bucket: your-org-otel
      s3_prefix: ashline-otlp
      s3_partition_format: "year=%Y/month=%m/day=%d"
    marshaler: otlp_json

service:
  pipelines:
    traces/ashline:
      receivers: [otlp]
      processors: [batch]
      exporters: [awss3/ashline]
```

### Analyze exported OTLP JSON

```bash
aws s3 sync s3://your-org-otel/ashline-otlp/ ./otlp-logs/
ashline analyze ./otlp-logs/ --since 30d --by app_id,feature
```

> Ashline CLI reads `resourceSpans` and `resourceLogs` strictly for `scope.name == "ashline"` or `ashline.marker == "event.v1"` (plus `filelog`-wrapped `event.v1` JSON bodies). HTTP, DB, and unrelated spans are silently ignored, and any forbidden payload attributes are rejected.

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
