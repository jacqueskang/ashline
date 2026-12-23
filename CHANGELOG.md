# Changelog

All notable changes to Ashline will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - Draft

Initial Phase 1 open-source release of the local-first Ashline cost attribution and optimization suite.

### Added

- **Unified Schemas & Validation**
  - `schema/event.v1.json` (Draft 2020-12) metadata-only LLM usage event contract with valid/invalid JSONL fixtures.
  - `schema/intel.v1.json` (Draft 2020-12) and baseline `intel/models.v1.json` snapshot for pull-only model pricing and capability metadata.
  - `scripts/validate_schema.py` validator checking schema compliance and referential integrity (`lossless_replacement` and `downgrade_candidates`).
- **Python Thin SDK (`ashline`)**
  - Zero mandatory runtime dependencies (stdlib only, Python `>= 3.10`), zero payload capture, zero outbound network calls by default, and fail-open behavior.
  - Client wrappers for `openai.OpenAI` and `openai.AsyncOpenAI` (`chat.completions.create`, sync/async, streaming and non-streaming, including OpenAI-compatible gateways via `base_url`).
  - `ashline.context(...)` scoping via `contextvars` and pluggable local exporters (`file` JSONL and `stdout`).
- **Go Core CLI (`ashline`)**
  - Zero-daemon local analyzer (`ashline analyze`) with zero external Go dependencies.
  - Grouping by `feature`, `model`, or `feature,model` with `table`, `json`, and `focus` (FOCUS 1.5 CSV) output formats.
  - Pull-only model intelligence pack loader with local cache (24h TTL, ETag support), `--intel`, `--offline`, `--refresh-intel`, and embedded fallback snapshot.
  - Deterministic, zero-token Tier 1 and Tier 2 cost optimization recommendations (`lossless_upgrade`, `prompt_caching`, `retry_error_waste`, `batch_api`, `downgrade_candidate`).
- **Release & Repository Governance**
  - GoReleaser v2 configuration for cross-platform static CLI binaries (`linux`, `darwin`, `windows`; `amd64`, `arm64`) with SHA-256 checksums.
  - Tag-triggered GitHub Actions release pipeline with SHA-pinned actions and PyPI OIDC Trusted Publishing.
  - `SECURITY.md`, `CONTRIBUTING.md`, and `CHANGELOG.md`.
