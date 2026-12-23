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
| [`schema/`](schema/) | Unified metadata contract (`event.v1.json`) and valid/invalid JSONL fixtures |
| [`cli/`](cli/) | Go core CLI (WIP) — local analyzer, pricing, optimization rules, and FOCUS export |
| [`sdks/python/`](sdks/python/) | Python thin SDK (WIP) — context-scoped LLM call metadata probe |
| [`scripts/`](scripts/) | Lightweight repository verification scripts |
| [`.github/`](.github/) | GitHub Actions CI workflows |

## Validate the Event Schema

Requires Python 3 and [`jsonschema`](https://pypi.org/project/jsonschema/):

```bash
pip install jsonschema
python3 scripts/validate_schema.py
```

The script validates `schema/event.v1.json` itself against JSON Schema Draft 2020-12, confirms every line in `schema/examples/valid.jsonl` passes, and confirms every line in `schema/examples/invalid.jsonl` is rejected.

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
