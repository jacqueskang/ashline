# Changelog

All notable changes to Ashline will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.8.0] - 2026-12-31

### Added

- `ashline serve` runs a stateless OTLP/HTTP (Protobuf & JSON, gzip supported) to Prometheus `/metrics` exporter with rolling hourly recommendation windows, bounded series cardinality (`--max-series`), `/healthz`, and daily intel pack hot-refresh. Zero database, zero custom web UI.
- Multi-arch container image published to GHCR (`ghcr.io/jacqueskang/ashline`, `linux/amd64` + `linux/arm64`) on version tags via `release.yml`.
- Kubernetes single-replica manifest (`examples/k8s/ashline-exporter.yaml`) and importable Grafana dashboard JSON (`examples/grafana/ashline-dashboard.json`) with Data Links to rule docs and the public simulator.

### Changed

- Separated the GitHub Pages website and public model price feed into `site/` (with dedicated `/local/` and `/production/` guides), keeping `docs/` strictly for Markdown documentation.

## [0.7.0] - 2026-12-31

### Added

- `ashline capture` accepts OTLP/HTTP Protobuf traces on `127.0.0.1:4318/v1/traces` and prints a cost report when you press Ctrl+C. Try your own GenAI model calls locally without a Collector or a JSONL export.
- Capture confirms when traces arrive, shows how many spans carry token usage, and reports how many calls used a provider fallback. It shares the analysis options and table, JSON, and FOCUS CSV formats with `ashline analyze`.

### Changed

- The homepage Quickstart shows how to capture a first cost report and links existing OTLP archives to the production workflow.

## [0.6.3] - 2026-12-31

### Fixed

- OTLP analysis can recover a model or provider from parent spans in the same trace and service when the usage span omits them. This works across export batches and rotated files.
- Diagnostics identify usage spans that still lack a model or provider.

### Added

- Use `--provider-fallback` or `provider_fallback` in `ashline.toml` when the trace omits the pricing provider.

## [0.6.2] - 2026-12-30

### Changed

- Terminal recommendation tables keep the cost table's grouping columns in the same order, with separate model and provider columns when the cost view groups at a higher level. For example, `--by app_id` still shows one cost row per service while each recommendation identifies its model and provider.

## [0.6.1] - 2026-12-30

### Changed

- Cost and recommendation reports share the grouping selected by `--by`. Recommendations show their full scope and evaluate each provider and model separately.
- `--by agent` groups by standard `gen_ai.agent.name` on the model-call span. Use `agent` in place of `feature` in CLI commands, JSON rows, and FOCUS tags.

### Removed

- Custom feature mapping (`--otel-feature-attr` and `otel_feature_attr`), the legacy `team` grouping, and the global unattributed summary. Agent reports show `(unnamed)` when the span has no agent name.

## [0.6.0] - 2026-12-30

### Changed

- `ashline analyze` reads OTLP JSON GenAI model-call spans directly from a path or stdin. Reports default to service and model, using `service.name`. Feature reports default to `gen_ai.agent.name` on the model-call span.
- GenAI attribute mapping recognizes standard cache-write, reasoning-token, reasoning-level, and streaming fields.
- GitHub Releases distributes the Go CLI, and the quickstart uses OTLP demo exports and OpenTelemetry's OpenAI and Anthropic instrumentation.

### Removed

- The Ashline Python SDK and public `event.v1.json` input, native Ashline JSONL, marked Ashline OTLP, and OTLP log input. Use `v0.5.1` to analyze existing legacy files.
- The `--otel-genai` option, its `otel_genai` configuration key, and the implicit `.ashline` input path.
- Python SDK publishing from the release workflow. Previously published packages remain available.

## [0.5.1] - 2026-12-30

### Changed
- **`ASH201` one-tier downgrade & visible output**: Relies on the intel pack's single-tier `downgrade_candidates`, removes the 300-token output cap for `mid` targets (e.g., `Opus → Sonnet`), and uses visible output tokens (excluding reasoning tokens) for `mini`/`nano` targets.
- **Model Intel single source of truth**: Moved the tracked intel pack to `docs/intel/v1/models.json`; CLI builds, WASM builds, GoReleaser, CI, and pre-commit sync `cli/internal/intel/snapshot.v1.json` on the fly.
- **`/models/` Simulator UX**: Explicitly labeled `Provider`, `Tier`, `Family`, and `Region` in model details, and updated recommendation cards to show monthly-only negative savings and negative percentage of total cost.

## [0.5.0] - 2026-12-30

### Added

- **Zero-SDK standard `gen_ai.*` OpenTelemetry scanning (`--otel-genai`, `--otel-feature-attr`)**: scan existing OTLP JSON spans and logs from OpenLLMetry, OpenInference, Logfire, or any language's OTel SDK without installing an Ashline SDK or modifying app code. Supports both new and legacy `gen_ai.*` conventions, provider normalization (`gcp.vertex_ai` → `vertex`, `aws.bedrock` → `bedrock`, `azure.ai.openai` → `azure`, `google_genai` → `google`), leaf-LLM span filtering, error/HTTP status mapping for `ASH107`, and in-memory prompt/message payload stripping.
- **Project config file (`ashline.toml` / `--config`)**: auto-load `./ashline.toml` (or pass `--config <file>`) for persistent `ignore`, `exclude_providers`, `otel_genai`, `otel_feature_attr`, `offline`, and `intel` settings with strict unknown-key validation and `CLI > ashline.toml > default` precedence.

### Fixed

- **Python SDK streaming & `instrument()` parity**: forward `reasoning_extractor` in `instrument()` streaming wrappers, default `request_metadata=kwargs` in `open_stream_manager`, and add fail-open protection around stream manager `config_resolver`.
- **CLI UTF-8 table alignment & rule consistency**: compute main table column widths by rune count (`utf8.RuneCountInString`), unify `ASH106` scope format to `feature / model`, and deduplicate `recommend.Accumulator.Add` / `AddAggregate`.

### Removed

- **CLI surface cleanup**: removed the `prune` subcommand (`--keep`, `--before`, `--dry-run`), `--no-dedupe` (deduplication is now always enabled), and `--intel-url` flag (`ASHLINE_INTEL_URL` env var remains supported).

## [0.4.4] - 2026-12-29

### Changed

- **CLI recommendation savings column**: format estimated savings with negative signs and percentage of total spend (e.g. `-$128.57 (-49.6%)`) so every row shares a consistent denominator.
- **Active downgrade preference (`ASH201`)**: prefer active (non-deprecated) downgrade candidates over deprecated ones when evaluating model downgrades.
- **Model Comparison redesign (`/compare/`)**: anchor-model workflow that auto-matches same-tier competitors across core providers and native models, plus a dedicated same-model cross-cloud hosts table.
- **Website refresh**: unified responsive navbar on Bulma v1 dark mode (Nordic Soft Slate palette), new Ember & Ashline brand icon/favicon, and streamlined above-the-fold homepage UX.

## [0.4.3] - 2026-12-29

### Changed

- **Flat recommendation tables in CLI**: replaced nested recommendation lists with flat, dynamically aligned 3-column tables (`FEATURE`, `ACTION` with inline `[ASHxxx]` codes, and right-aligned `EST. SAVINGS`) under `Tier 1 recommendations (safe quick wins)` and `Tier 2 recommendations (verify quality first)`.
- **Homepage & README sample outputs**: synced terminal previews with the new flat table layout.

## [0.4.2] - 2026-12-29

### Added

- **Unique rule codes (`ASH101`–`ASH203`) & `--ignore` flag**: added static-analysis-style permanent codes in CLI output, JSON (`rule_code` alongside `rule_id`), and Simulator cards, plus `--ignore` rule suppression (supports codes or `rule_id`s, errors on unknown values) and full reference docs in `docs/rules.md`.
- **Simulator model details panel**: added a rich left-column Selected Model panel displaying full standard & long-context pricing, specs/capabilities, lifecycle dates, and clickable upgrade/downgrade model switching.

### Changed

- **Plain-English grouped CLI recommendations**: replaced `[ASH105 · Tier 1]` prefixes with `Safe quick wins (no quality loss)` and `Worth testing (verify quality first)` sections, clean unbracketed rule codes, and a concise `--ignore` / docs tip footer.
- **Modular recommendation rules**: refactored `cli/internal/recommend` into `helpers.go` and 10 self-contained `rule_ash*.go` files registered via `rules.go`.
- **README & homepage sync**: rewrote `README.md` to highlight market-aware optimization for technical and non-technical readers and refreshed homepage sample outputs.

### Removed

- **Removed `--stay-in-cloud` flag**: removed hardcoded cloud-only filtering in favor of `--ignore ASH203` and `--exclude-providers`.

## [0.4.1] - 2026-12-29

### Added

- **Same-price `lossless_upgrade` recommendations**: Go CLI now emits a Tier 1 `lossless_upgrade` suggestion (`same-price upgrade`, without fabricated savings figures) when a compatible newer replacement model in the same provider/family has the same cost (`calls >= 10`).

### Fixed

- **Deprecated model double-skip fix**: evaluated `lossless_upgrade` before `deprecated_model` so deprecated models whose only compatible replacement is more expensive still emit `deprecated_model` instead of being silently skipped.
- **Website & README version badges**: updated landing page (`docs/index.html`) and `README.md` from `v0.3.0` to `v0.4.1`.

## [0.4.0] - 2026-12-29

### Added

- **Lifecycle, lineage, and long-context pricing schema (`intel.v1`)**: extended `schema/intel.v1.json` and Go CLI parser with optional `release_date`, `model_family`, `long_context_threshold_tokens`, `long_context_input_per_1m`, `long_context_output_per_1m`, `long_context_cached_input_per_1m`, and `long_context_cache_write_per_1m` (with `dependentRequired` validation). Renamed `deprecated_at` to `deprecated_date` for consistency with `release_date`.
- **Long-context tiered pricing & `long_context_tier_cliff` diagnostic**: Go CLI prices events crossing `long_context_threshold_tokens` at the long-context tier rates and emits a Tier 1 `long_context_tier_cliff` recommendation quantifying the cost premium above base rates.
- **Production-grade rule safeguards (zero Event Schema changes)**:
  - `cache_write_overhead` (Tier 1): flags prompt caching configurations where cache-write premiums exceed cache-read savings.
  - `batch_api` stream filter: suppresses `batch_api` recommendations for groups where `is_stream` accounts for ≥50% of calls or when `"batch"` is absent from `supported_apis`.
  - `excessive_retries` (Tier 1): quantifies high retry/failure rates (using `outcome_status != "success"` or `status_code >= 400`) and reports observed error token spend without fabricating amounts for unpriced failures.
- **`/models/` & `/compare/` UI updates**: displays `release_date`, `deprecated_date`, and active long-context tier pricing badges in `/models/`, and adds `Release date` and `Long-context tier` rows in `/compare/`.

## [0.3.0] - 2026-12-26

### Added

- **Cross-provider pricing & model capability metadata (`intel.v1`)**: extended `schema/intel.v1.json` in place with `canonical_model`, `region_scope`, `supports_reasoning`, `reasoning_effort_levels`, `min_cache_tokens`, `max_context_tokens`, `supports_tool_calling`, `supports_structured_outputs`, `supported_apis`, `status`, `deprecated_at`, and controlled display `best_for_tags`. Refreshed `docs/intel/v1/models.json` and embedded snapshot to 146 models covering Amazon Bedrock, Google Vertex AI, Microsoft Foundry (`azure`), OpenRouter, DeepInfra, Together, and Fireworks pricing spreads.
- **Provider-specific pricing lookup**: added `LookupByProvider(provider, model)` and `CandidatesByCanonical(canonicalModel)` in the Go CLI so `analyze` and `focus` export price calls accurately by `(provider, model)`.
- **Zero-payload reasoning & capability telemetry (`event.v1`)**: added optional `tokens_reasoning`, `reasoning_effort`, `uses_tools`, and `uses_structured_output` fields across `schema/event.v1.json`, Python SDK (`wrap()`, `instrument()`, `record()`, OpenAI Chat/Responses, Google GenAI including nested `config`, Mistral, Anthropic), OTel exporter, and Go CLI event/OTLP parsers.
- **New optimization rules & hard capability filters**:
  - `overthinking_effort` (Tier 2): flags high reasoning-token overhead with short visible output and suggests lowering `reasoning_effort` on the same model before switching.
  - `cross_provider_switch` (Tier 2): compares same-canonical-model hosting providers using actual traffic & cache hit rates (falling back to full input rates when a target lacks caching), with `--exclude-providers` and `--stay-in-cloud` CLI flags.
  - `deprecated_model` (Tier 1) migration alerts, `min_cache_tokens` gating for `prompt_caching`, and `max_context_tokens` / tool calling / structured output compatibility filtering for upgrade and downgrade candidates.
- **Microsoft Foundry & DeepInfra `base_url` inference**: added `openai.azure.com`, `services.ai.azure.com`, `models.ai.azure.com`, `cognitiveservices.azure.com` → `azure`, and `deepinfra.com` → `deepinfra` in Python SDK.
- **`/models/` calculator enhancements**: added cross-provider monthly cost comparison (deduplicated by `(provider, region_scope)`), model capability badges, and table capability filters.

### Fixed

- Aligned `overthinking_effort` visible-output and reasoning-share denominator strictly to events reporting `tokens_reasoning`.
- Removed over-strict OTLP attribute rejection so non-sensitive host attributes no longer drop valid Ashline spans, and relaxed `reasoning_effort_levels` validation to match `schema/intel.v1.json`.
- Moved calculator tests out of the published `docs/models/` directory to `scripts/models_calculator.test.cjs`.

## [0.2.5] - 2026-12-26

### Added

- Moonshot AI / Kimi (`moonshot.ai`, `moonshot.cn`) automatic `provider="moonshotai"` inference from `base_url`.
- `ashline.wrap(OpenAI())` coverage for `chat.completions.parse`, `beta.chat.completions.parse`, `responses.parse`, and `with_options()` / `copy()` derived clients (via dynamic `__getattr__` re-wrapping that preserves `hasattr`).
- `_EmitProtocol` in `ExporterArg` for duck-typed `.emit(event)` sinks (removing `# type: ignore` from typed callers).
- Versioned `.githooks/pre-commit` hook mirroring CI checks.

### Fixed

- Module-level per-UTC-day prune throttling for `_DailyFileExporter` (preventing repeated directory scans on `ashline.record()`), directory-level write locking, and fail-open guards around stream wrapping and instrumentation preparation.

### Changed

- Unified Anthropic & OpenAI Responses streaming context-manager proxies into `_stream_manager.py`, split `docs/index.html` into `docs/styles.css` and `docs/app.js` with dedicated `LangChain` & `MAF` tabs, and excluded `docs/**/*.md` from GitHub Pages.

## [0.2.4] - 2026-12-26

### Added

- Explicit, idempotent, and reversible `ashline.instrument(...)` / `ashline.uninstrument()` class-method instrumentation for OpenAI, Anthropic, Google Gemini, and Mistral with `ContextVar` (`_in_flight`) reentrancy protection and 5-tier config precedence (`context > wrap > instrument > env > default`).
- OpenAI `responses.stream()` sync/async context-manager support across both `wrap()` and `instrument()`.
- Framework integration recipes in `docs/framework-recipes.md` (LangChain, Microsoft Agent Framework, and custom `ashline.record(...)` hooks).

### Changed

- Simplified `README.md` for faster onboarding and updated `docs/index.html` with a Frameworks (`ashline.instrument`) Quickstart tab.

## [0.2.3] - 2026-12-25

### Fixed

- Highlight `retry_error_waste` failure and retry statistics prefix in red in `--format table` ANSI output to match the landing page showcase.

### Changed

- Updated `README.md` and `docs/index.html` messaging to highlight daily-updated LLM market intelligence across 124+ models and 65+ curated upgrade/downgrade paths.

## [0.2.2] - 2026-12-25

### Added

- Zero-dependency ANSI terminal colors for `ashline analyze --format table` with automatic TTY detection, `NO_COLOR` / `CLICOLOR_FORCE` / `TERM=dumb` support, and `--color auto|always|never` flag.

### Changed

- Serve the daily model intelligence pack statically from `docs/intel/v1/models.json` via a pure-static GitHub Pages workflow (`pages.yml`), validated alongside `intel/models.v1.json` in `scripts/validate_schema.py`.

## [0.2.1] - 2026-12-25

### Added

- **Go CLI Azure log envelope unwrapping**: Added support for unwrapping `resultDescription`, `ResultDescription`, `Message`, `Log`, and nested `properties` envelopes for Azure App Service, Container Apps, and Log Analytics / Application Insights.

### Changed

- **Progressive-disclosure landing page & explicit upstream filtering**: Reordered and simplified `docs/index.html`, and updated `docs/production-recipes.md` with explicit upstream `"ashline":"event.v1"` / `instrumentation_scope.name` filtering across Kubernetes, AWS Lambda, GCP Cloud Run, Azure (server-side Log Analytics KQL + Blob Storage), and OpenTelemetry (Collector `filter` processor + built-in `file` exporter without S3 dependency).

## [0.2.0] - 2026-12-25

### Added

- **Go CLI streaming archive ingest & cloud log unwrapping**: `ashline analyze` now supports multiple paths, recursive directory scanning, transparent gzip magic-byte decompression (files and `stdin`), bounded per-line scanning, automatic unwrapping of K8s CRI / Docker / CloudWatch (`DATA_MESSAGE` batches) / Firehose concatenated JSON / GCP (`jsonPayload`/`textPayload`) log envelopes, separation of ordinary business log noise (`ignored_lines`) from malformed Ashline events (`skipped_lines`), 128-bit SHA-256 `event_id` deduplication (`--no-dedupe`), half-open `--until` date windows (with +1 day conservative date-path pruning buffer), and multi-dimension `--by` (`feature`, `model`, `app_id`, `team`, `env`).
- **Go CLI read-only Ashline OTLP JSON ingest**: Automatically detects and whitelist-decodes `resourceSpans` / `resourceLogs` strictly for Ashline-emitted telemetry (`scope.name == "ashline"`, `ashline.marker == "event.v1"`, or `filelog`-wrapped `event.v1` JSON bodies) while ignoring non-Ashline and third-party GenAI spans and rejecting forbidden payload attributes.
- **Python SDK pluggable exporters**: Added `stderr`, optional soft-import `otel` (`pip install "ashline[otel]"`, reuses host `TracerProvider` with zero mandatory dependencies or background threads), and custom callable / duck-typed `.emit()` exporters across `ashline.wrap()` and `ashline.record()`.
- **Optional `"ashline": "event.v1"` event marker**: Added to `schema/event.v1.json` (non-required, full backward compatibility with `v0.1.x` logs), emitted automatically by the Python SDK, and prioritized by the Go CLI for unambiguous log routing and error classification.
- **Production deployment recipes**: Added `docs/production-recipes.md` covering K8s Fluent Bit, AWS Lambda Firehose, GCP Cloud Run, OTel Collector, and custom Python callbacks.
- **Technical SEO & landing page assets**: Added `docs/og-image.png`, `docs/robots.txt`, `docs/sitemap.xml`, `docs/llms.txt`, canonical/OG/Twitter meta tags, JSON-LD structured data, static pre-rendered CLI/SDK output, README comparison table, and expanded PyPI keywords/URLs.

### Changed

- **Streaming `O(groups)` aggregation**: Converted `analyze`, `recommend`, and `focus` packages to incremental streaming accumulators while preserving existing slice-based helper APIs.
- **Quickstart & PyPI docs**: Updated 5-second tryout commands to stream `examples/demo.jsonl` over `stdin` without `--offline`, removed obsolete `grep` from `kubectl logs` examples, and fixed the relative `schema/event.v1.json` link in `sdks/python/README.md` to an absolute GitHub URL.

## [0.1.5] - 2026-12-23

### Added

- **Python SDK UTC daily log rotation & opt-in retention**: Default zero-config exporter now writes `.ashline/events-YYYY-MM-DD.jsonl` (multi-process `O_APPEND` safe). Explicit single-file `log_path` / `ASHLINE_LOG_PATH` stays single-file for full backward compatibility unless `ASHLINE_ROTATE=daily` is set (`ASHLINE_ROTATE=none` forces single `events.jsonl`). Optional `ASHLINE_RETENTION_DAYS=<N>` prunes expired daily files at most once per UTC day without deleting undated `events.jsonl` or unrelated files.
- **Go CLI directory scanning, `--since`, and `ashline prune`**: `ashline analyze` now defaults to scanning `.ashline/` (supporting daily rotated files, legacy `events.jsonl`, explicit single files, and `-` stdin) and adds `--since <range>` (`7d`, `24h`, `YYYY-MM-DD`, RFC 3339) to skip out-of-range files. Added `ashline prune [dir] (--keep <Nd> | --before <YYYY-MM-DD>) [--dry-run]` to safely remove expired daily files while preserving undated `events.jsonl`.

## [0.1.4] - 2026-12-23

### Added

- **Native `google-genai` Python SDK wrapper**: Support for `google.genai.Client` (`models.generate_content`, `models.generate_content_stream`, `aio.models.generate_content`, `aio.models.generate_content_stream`) with `thoughts_token_count` output normalization, `tool_use_prompt_token_count` input normalization, `cached_content_token_count` preservation, and `APIError.code` status extraction.
- **Native `mistralai` Python SDK wrapper**: Support for `mistralai.Mistral` (`chat.complete`, `chat.stream`, `chat.complete_async`, `chat.stream_async`) with `CompletionEvent.data` chunk unwrapping, prompt cache token extraction, and `SDKError.raw_response.status_code` extraction.
- **OpenAI-compatible `base_url` auto-detection & `ashline.record(...)`**: `ashline.wrap()` now infers normalized `provider` from `base_url` for Mistral, DeepSeek, xAI, Google Gemini, OpenRouter, Groq, Together, Fireworks, and Perplexity; `ashline.record(...)` provides a fail-open manual metadata helper for any other native or custom SDK.
- **6-provider automated daily Model Intelligence API**: Expanded `intel/curated.v1.json` and `cli/cmd/intelgen` to auto-ingest active text models from **OpenAI, Anthropic, Google, DeepSeek, xAI, and Mistral** (120+ models, LiteLLM Batch enrichment, model-count-drop and price-jump circuit breakers) while keeping curated recommendation rules human-reviewed.

### Changed

- **Modular architecture refactor**: Split monolithic Python SDK (`_wrap.py` / `test_sdk.py`) into `_core.py`, `_stream.py`, `_providers/*`, and per-module test suites with shared zero-payload contract helpers; split Go `cli/cmd/intelgen` and `cli/internal/intel` into single-responsibility files (all source/test files under 500 lines, zero new runtime dependencies).
- **Landing page (`docs/index.html`)**: Updated version badges/links to `v0.1.4`, expanded Hero/Architecture/Bento copy for 4 native SDKs + 6-provider daily intel API, added `Gemini` and `Mistral` interactive Quickstart tabs, and linked the live daily intel API in the footer.

## [0.1.3] - 2026-12-23

### Changed

- Point Go CLI default pull-only model intelligence URL (`DefaultURL`) to the daily auto-updated GitHub Pages static API (`https://jacqueskang.github.io/ashline/intel/v1/models.json`), powered by dual-source (`models.dev` + `LiteLLM`) generation, curated overlay (`intel/curated.v1.json`), and automated anomaly guardrails.

## [0.1.2] - 2026-12-23

### Added

- **One-line verified CLI installer (`scripts/install.sh`)**: POSIX `sh` installer for Linux and macOS (`amd64` / `arm64`) that resolves the latest release tag, verifies SHA-256 against `checksums.txt`, installs to `${ASHLINE_INSTALL_DIR:-$HOME/.local/bin}/ashline`, and prints a `PATH` hint when needed.
- **Production container & agent framework docs**: Added `ASHLINE_EXPORTER=stdout` Kubernetes log-piping recipe and custom-client agent framework compatibility guidance in `README.md` and `cli/README.md`.

### Changed

- **Realistic 7-day demo dataset (`examples/demo.jsonl`)**: Replaced the 30-event toy log with 454 zero-payload events spanning 7 days (~$259/week) across dated snapshots and gateway-prefixed model IDs (`claude-opus-4-1-20250805`, `claude-3-5-sonnet-20241022`, `gpt-4o-2024-08-06`, `claude-sonnet-4-5-20250929`, `openai/gpt-4o`, `gpt-4.1-mini-2025-04-14`) with zero unpriced models and all 5 deterministic recommendation rules demonstrated.
- **Landing page (`docs/index.html`)**: Upgraded hero install strip to a `CLI` / `Python SDK` toggle pill, synced all 4 interactive terminal tabs and cost-share bar verbatim with the new demo output, and bumped version links to `v0.1.2`.

### Fixed

- **Model ID snapshot & gateway-prefix normalization (`cli/internal/intel`, `cli/internal/recommend`)**: Added `Pack.LookupCanonical` (and delegated `Pack.Lookup` to it) so dated snapshots (`-YYYY-MM-DD`, `-YYYYMMDD`, `-latest`) and gateway prefixes (e.g. `openai/gpt-4o`, `openrouter/openai/gpt-4o-2024-08-06`) resolve cleanly for pricing and recommendations while preserving original `ev.Model` strings. Added self-replacement guard (`canonicalID != spec.LosslessReplacement`) in `recommend.Generate`.

## [0.1.1] - 2026-12-23

### Fixed

- Upgrade `pypa/gh-action-pypi-publish` to `v1.14.3` (`twine 7.0.0`) so PEP 639 (`Metadata-Version 2.4+`) Python SDK wheels and sdists publish cleanly to PyPI via OIDC Trusted Publishing.

## [0.1.0] - 2026-12-23

Initial Phase 1 open-source release of the local-first Ashline cost attribution and optimization suite.

### Added

- **Unified Schemas, Intel Snapshot & Demo**
  - `schema/event.v1.json` (Draft 2020-12) metadata-only LLM usage event contract with valid/invalid JSONL fixtures.
  - `schema/intel.v1.json` (Draft 2020-12) and expanded `intel/models.v1.json` snapshot (`2026-12-23.2`, 18 verified OpenAI & Anthropic models including `gpt-5` family, `o3`/`o4-mini`, `claude-sonnet-4-20250514`, `claude-3-7-sonnet-20250219`, `claude-3-5-haiku-20241022`, and `claude-opus-4-1-20250805`).
  - Zero-API-key `examples/demo.jsonl` (30 mixed OpenAI & Anthropic events) validated by `scripts/validate_schema.py`.
  - `scripts/validate_schema.py` validator checking schema compliance, demo events, and referential integrity (`lossless_replacement` and `downgrade_candidates`).
- **Python Thin SDK (`ashline`)**
  - Zero mandatory runtime dependencies (stdlib only, Python `>= 3.10`), zero payload capture, zero outbound network calls by default, and fail-open behavior.
  - Client wrappers for `openai.OpenAI` and `openai.AsyncOpenAI`: `chat.completions.create` and `responses.create` (sync/async, streaming and non-streaming, including OpenAI-compatible gateways via `base_url`).
  - Client wrappers for `anthropic.Anthropic` and `anthropic.AsyncAnthropic`: `messages.create` (sync/async, streaming and non-streaming) and `messages.stream` (sync/async context managers), with prompt cache read/write normalization into `tokens_in`, `tokens_cached`, and `tokens_cache_write`, plus `anthropic.APITimeoutError` classification.
  - `ashline.context(...)` scoping via `contextvars` and pluggable local exporters (`file` JSONL and `stdout`).
  - Optional dependency extras `openai` and `anthropic` in `pyproject.toml`.
- **Go Core CLI (`ashline`)**
  - Zero-daemon local analyzer (`ashline analyze`) with zero external Go dependencies.
  - Grouping by `feature`, `model`, or `feature,model` with `table`, `json`, and `focus` (FOCUS 1.5 CSV) output formats.
  - Prompt cache write (`tokens_cache_write`) pricing support across `intel`, `pricing`, `analyze`, `recommend`, and `focus` with safe clamping against `tokens_in` and fallback to `input_per_1m` when `cache_write_per_1m` is absent.
  - Pull-only model intelligence pack loader with local cache (24h TTL, ETag support), `--intel`, `--offline`, `--refresh-intel`, and embedded fallback snapshot synced with `intel/models.v1.json`.
  - Deterministic, zero-token Tier 1 and Tier 2 cost optimization recommendations (`lossless_upgrade`, `prompt_caching`, `retry_error_waste`, `batch_api`, `downgrade_candidate`).
- **Release & Repository Governance**
  - GoReleaser v2 configuration for cross-platform static CLI binaries (`linux`, `darwin`, `windows`; `amd64`, `arm64`) with SHA-256 checksums.
  - Tag-triggered GitHub Actions release pipeline with SHA-pinned actions and PyPI OIDC Trusted Publishing.
  - Inverted-pyramid `README.md` with verbatim demo CLI output, `SECURITY.md`, `CONTRIBUTING.md`, and `CHANGELOG.md`.
