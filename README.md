# Ashline

Local-first AI cost attribution and optimization — find out which feature spent what, and which model or strategy offers better value.

> **Status:** Phase 1 (Work in Progress). Event Schema v1 is available; the Python thin SDK and Go core CLI are under active development.

## Core Principles

- **Zero payload:** Strictly excludes prompts, responses, and API keys.
- **Zero proxy:** LLM calls go directly to your provider; no online proxy sits in the critical path.
- **Local-first:** No account or outbound telemetry required by default.

## Repository Layout

| Path | Description |
| --- | --- |
| [`schema/`](schema/) | Unified metadata contracts (`event.v1.json`, `intel.v1.json`) and valid/invalid JSONL fixtures |
| [`intel/`](intel/) | Versioned pull-only model intelligence snapshots (`models.v1.json`) |
| [`cli/`](cli/) | Go core CLI — local analyzer, pull-only intel cache, deterministic Tier 1/2 rules |
| [`sdks/python/`](sdks/python/) | Python thin SDK — context-scoped LLM call metadata probe |
| [`scripts/`](scripts/) | Lightweight repository verification scripts |
| [`.github/`](.github/) | GitHub Actions CI workflows |

## Validate Schemas & Intel Snapshot

Requires Python 3 and [`jsonschema`](https://pypi.org/project/jsonschema/):

```bash
pip install jsonschema
python3 scripts/validate_schema.py
```

The script validates `schema/event.v1.json` (and its valid/invalid JSONL fixtures) as well as `schema/intel.v1.json` and `intel/models.v1.json` (including referential integrity for `lossless_replacement` and `downgrade_candidates`).

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
