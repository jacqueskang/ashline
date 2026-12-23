# Ashline

Local-first AI cost attribution and optimization — find out which feature spent what, and which model or strategy offers better value.

> **Status:** Phase 1 (`v0.1.0`). Local-first metadata schema, Python OpenAI thin SDK, and Go analyzer CLI are ready for early adopters.

## Core Principles

- **Zero payload:** Strictly excludes prompts, responses, headers, and API keys.
- **Zero proxy:** LLM calls go directly to your provider; no online proxy sits in the critical path.
- **Local-first:** No account or outbound telemetry required by default.

## Phase 1 Support Scope

**Currently supported (`v0.1.0`):**

- **Python SDK (`ashline`)**:
  - `openai.OpenAI` and `openai.AsyncOpenAI` via `client.chat.completions.create` (sync/async, streaming and non-streaming, including OpenAI-compatible gateways via `base_url`)
  - Context-scoped attribution tags via `ashline.context(...)` (`contextvars`)
  - Pluggable local exporters: `file` JSONL (default: `.ashline/events.jsonl`) and `stdout`
- **Go CLI (`ashline`)**:
  - `ashline analyze` grouped by `feature`, `model`, or `feature,model`
  - Output formats: `table`, `json`, and `focus` (FOCUS 1.5 CSV export)
  - Pull-only model intelligence pack with local caching (24h TTL, ETag), `--intel <file>`, `--offline`, `--refresh-intel`, and embedded fallback snapshot
  - Deterministic, zero-token Tier 1 and Tier 2 optimization recommendations
- **Schemas & Intel Snapshot**:
  - `schema/event.v1.json` and `schema/intel.v1.json` (JSON Schema Draft 2020-12)
  - Baseline `intel/models.v1.json` snapshot

**Planned next (not yet in `v0.1.0`):**

- `anthropic` SDK instrumentation
- OpenAI `responses.create` instrumentation

## Quickstart

### 1. Install or Build

**Python SDK** (Python `>= 3.10`, zero mandatory runtime dependencies):

```bash
pip install ashline
# or from source during local development:
pip install -e sdks/python
```

**Go CLI** (pre-built binaries for Linux, macOS, and Windows are published on [GitHub Releases](https://github.com/jacqueskang/ashline/releases), or build from source with Go 1.26+):

```bash
cd cli
go build -o ashline ./cmd/ashline
```

### 2. Capture Usage Metadata & Analyze Locally

```python
from openai import OpenAI
import ashline

client = ashline.wrap(OpenAI(), app_id="support-bot")

with ashline.context(feature="refund-reply", session_id="sess_123"):
    resp = client.chat.completions.create(
        model="gpt-4.1-mini",
        messages=[{"role": "user", "content": "Hello"}],
    )
```

```bash
# Inspect spend by feature with deterministic recommendations
ashline analyze

# Analyze offline and export FOCUS 1.5 CSV
ashline analyze --offline --format focus > costs.focus.csv
```

See [`sdks/python/README.md`](sdks/python/README.md) and [`cli/README.md`](cli/README.md) for full options and environment variables.

## Repository Layout

| Path | Description |
| --- | --- |
| [`schema/`](schema/) | Unified metadata contracts (`event.v1.json`, `intel.v1.json`) and valid/invalid JSONL fixtures |
| [`intel/`](intel/) | Versioned pull-only model intelligence snapshots (`models.v1.json`) |
| [`cli/`](cli/) | Go core CLI — local analyzer, pull-only intel cache, deterministic Tier 1/2 rules, FOCUS 1.5 CSV export |
| [`sdks/python/`](sdks/python/) | Python thin SDK — context-scoped LLM call metadata probe |
| [`scripts/`](scripts/) | Lightweight repository verification scripts |
| [`.github/`](.github/) | GitHub Actions CI and release workflows |

## Documentation & Governance

- [CHANGELOG.md](CHANGELOG.md) — Release history (Keep a Changelog + SemVer)
- [CONTRIBUTING.md](CONTRIBUTING.md) — Local test commands, commit conventions, and PR guidelines
- [SECURITY.md](SECURITY.md) — Zero-payload security guarantees and private vulnerability reporting

## Verify Locally

```bash
pip install jsonschema
python3 scripts/validate_schema.py
```

The script validates `schema/event.v1.json` (and its valid/invalid JSONL fixtures) as well as `schema/intel.v1.json` and `intel/models.v1.json` (including referential integrity for `lossless_replacement` and `downgrade_candidates`).

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
