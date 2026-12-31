# Ashline

**Turn GenAI traces into local LLM cost reports and savings suggestions.**

Ashline analyzes OpenTelemetry GenAI model-call spans against a daily model price and capability feed. See estimated spend by service and model, check savings opportunities, and export FOCUS 1.5 CSV from one Go binary.

[Releases](https://github.com/jacqueskang/ashline/releases) · [Savings Simulator](https://jacqueskang.github.io/ashline/models/) · [Compare Models](https://jacqueskang.github.io/ashline/compare/) · [Daily Model Pricing JSON](https://jacqueskang.github.io/ashline/intel/v1/models.json)

## Try It

Install the standalone CLI on Linux or macOS. Windows binaries are available in [GitHub Releases](https://github.com/jacqueskang/ashline/releases).

```bash
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/scripts/install.sh | sh
```

Run the bundled OTLP demo with no model API credentials:

```bash
curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo-otlp.jsonl \
  | ashline analyze -
```

[Try the browser simulator](https://jacqueskang.github.io/ashline/models/) if you want to compare model prices without installing the CLI.

## Capture Traces Locally

In one terminal, start a foreground capture:

```bash
ashline capture --port 14318
```

Ashline listens at `http://127.0.0.1:14318/v1/traces`. In another terminal, configure your app's OpenTelemetry exporter to send traces to that Ashline address:

```bash
export OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/protobuf
export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:14318/v1/traces
```

Start the app and run a few model calls. Exit the app or flush its exporter, then press **Ctrl+C** in Ashline to print the cost report. Capture listens only on loopback. Raw spans are processed in memory, so this workflow needs no Collector or JSONL export. For Codex, set the Ashline URL in [Codex’s trace exporter configuration](cli/README.md#codex-cli). See the [CLI capture guide](cli/README.md#capture-local-traces) for other options and troubleshooting.

## Analyze Your Own Traces

Use the [production recipes](docs/production-recipes.md) to export GenAI model-call spans to OTLP JSON. If your Python application has no telemetry yet, follow the [OpenAI and Anthropic setup](docs/framework-recipes.md). The local Collector recipe is for exporting the spans. Analysis runs once per invocation in Ashline.

```bash
# Estimate spend by service and model
ashline analyze ./otel-traces.jsonl

# Group by agent or workflow when the model-call span carries gen_ai.agent.name
ashline analyze ./otel-traces.jsonl --by agent,model

# Compare deployment environments
ashline analyze ./otel-traces.jsonl --by env,app_id,model

# Export FinOps FOCUS 1.5 daily rollups
ashline analyze ./otel-traces.jsonl --format focus > costs.focus.csv
```

`app_id` comes from the OTel Resource's `service.name` and `env` from `deployment.environment.name`. Agent grouping uses `gen_ai.agent.name` on the model-call span. Calls without a name on that span appear as `(unnamed)` in agent reports and still count toward service and model totals.

Ashline estimates the cost of **observed, priceable usage**. Keep model-call spans unsampled when you need coverage across every request. To switch an existing SDK or raw `event.v1` JSONL integration, export GenAI OTLP spans for v0.6.0 or use [v0.5.1](https://github.com/jacqueskang/ashline/releases/tag/v0.5.1) to analyze historical data.

## What Ashline Finds for You

Ashline estimates spend from observed usage and daily-updated public model rates. The estimate can differ from provider invoices, especially for negotiated prices, sampled traces, missing token counts, or models without a matching hosting rate.

**Optimization opportunities to check first**

- **Newer models at lower or equal public rates** — finds same-provider candidates with compatible capabilities. Verify output quality on your own samples before switching.
- **Prompt caching opportunities** — uses token lengths and observed cache hits to estimate potential savings. Check whether your workload has reusable prefixes. Ashline also flags cache writes that cost more than they save.
- **Batch API discounts** — flags candidates based on call volume and streaming rate. Confirm that the workload can tolerate asynchronous completion.
- **Hidden long-context price jumps** — catches requests crossing 200K+ token thresholds where per-token rates jump sharply.
- **Retiring models & failed calls** — warns before a model is shut down and highlights observed failures with reported usage.

**Bigger Savings to Test First (verify quality on your samples)**

- **Overthinking reasoning models** — flags models spending most of their output on hidden thinking tokens where lowering effort cuts spend.
- **Smaller, cheaper models** — finds lower-tier candidates based on observed usage and known model capabilities.
- **Cheaper cloud hosting** — compares the same model across direct APIs and cloud hosts (Bedrock, Vertex AI, Azure, DeepInfra, Together AI, etc.).

<details>
<summary><strong>Technical details: all 10 local rules &amp; policy flags</strong></summary>

Every rule runs deterministically on your machine with zero LLM calls and zero prompt inspection. Suppress intentional rules with `--ignore ASH105,ASH203` (or by `rule_id`). See [`docs/rules.md`](docs/rules.md) for full details.

| Code | Tier | Rule ID | What It Checks |
| --- | --- | --- | --- |
| [`ASH101`](docs/rules.md#ash101--lossless_upgrade) | **Tier 1** | `lossless_upgrade` | Cheaper or same-price newer drop-in model on the same provider |
| [`ASH102`](docs/rules.md#ash102--deprecated_model) | **Tier 1** | `deprecated_model` | Active traffic on deprecated models with retirement dates & replacement targets |
| [`ASH103`](docs/rules.md#ash103--prompt_caching) | **Tier 1** | `prompt_caching` | Uncached repeatable prefixes (respects per-model `min_cache_tokens`) |
| [`ASH104`](docs/rules.md#ash104--cache_write_overhead) | **Tier 1** | `cache_write_overhead` | Workloads where prompt cache writes cost more than cache reads save |
| [`ASH105`](docs/rules.md#ash105--batch_api) | **Tier 1** | `batch_api` | Workloads with low observed streaming rates on models that support Batch |
| [`ASH106`](docs/rules.md#ash106--long_context_tier_cliff) | **Tier 1** | `long_context_tier_cliff` | Requests crossing per-model long-context pricing thresholds (e.g., >200K input tokens) |
| [`ASH107`](docs/rules.md#ash107--excessive_retries) | **Tier 1** | `excessive_retries` | Observed failures that can contribute to wasted spend |
| [`ASH201`](docs/rules.md#ash201--downgrade_candidate) | **Tier 2** | `downgrade_candidate` | Lower-tier candidates based on observed context and available capability metadata |
| [`ASH202`](docs/rules.md#ash202--overthinking_effort) | **Tier 2** | `overthinking_effort` | Reasoning models spending >50% of output on hidden thinking tokens |
| [`ASH203`](docs/rules.md#ash203--cross_provider_switch) | **Tier 2** | `cross_provider_switch` | Cheaper hosting for the same canonical model (`--exclude-providers`) |

</details>

### Always Up to Date With the AI Market

- **Auto-updated daily, zero CLI upgrades** — the CLI pulls a tiny read-only daily price & model list covering direct providers (OpenAI, Anthropic, Google, DeepSeek, xAI, Mistral, Moonshot AI) and cloud hosts (Bedrock, Vertex AI, Microsoft Foundry / Azure, DeepInfra, Together AI, Fireworks, Groq, OpenRouter). Pass `--offline` in air-gapped environments.
- **No-install browser tools** — non-engineers and teams can preview savings right now in the [**Savings Simulator**](https://jacqueskang.github.io/ashline/models/) or [**Model Compare**](https://jacqueskang.github.io/ashline/compare/) (same local engine running in your browser).
- **Free public pricing feed** — use our daily-updated static JSON directly with zero auth: `curl -s https://jacqueskang.github.io/ashline/intel/v1/models.json | head`

## Supported Inputs and Privacy

- **Input:** `capture` receives local OTLP/HTTP Protobuf traces. `analyze` reads OTLP JSON with `resourceSpans`, one complete export object per line. Pass a file, a directory of exports, gzip archives, or `-` for stdin. See the [production recipes](docs/production-recipes.md) for the required GenAI attributes.
- **Output:** terminal table, JSON, or FOCUS 1.5 CSV. Select dimensions and date ranges, suppress rules with `--ignore`, or set project options in `ashline.toml`.
- **Local analysis:** Ashline runs outside the model request path and only uses metadata for analysis and reports. Configure content capture and export destinations in your own OpenTelemetry pipeline.
- **Model prices:** the CLI can fetch the public price feed. Use `--offline` or `--intel <file>` to analyze without a network request from Ashline.

## Repository Layout

| Path | Description |
| --- | --- |
| [`cli/`](cli/) | Go CLI, deterministic recommendations, and FOCUS CSV export |
| [`examples/`](examples/) | OTLP demo and reproducible OpenAI and Anthropic exports |
| [`schema/`](schema/) | Public model intelligence schema |
| [`docs/`](docs/) | Website, model price feed, and OTel recipes |

[Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Release history](CHANGELOG.md) · [Feedback](https://github.com/jacqueskang/ashline/issues)

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
