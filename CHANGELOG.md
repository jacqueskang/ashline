# Changelog

All notable changes to Ashline will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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
