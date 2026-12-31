# Ashline Repository Guide

Instructions for coding agents working in `jacqueskang/ashline`.

## Repository Layout

- `cli/`: Go CLI (`ashline analyze`, `capture`, `serve`), local pricing/recommendation engine, OTLP ingestion, Prometheus exporter, FOCUS 1.5 export, and WASM build target.
- `site/`: GitHub Pages static website (homepage, `local/`, `production/`, interactive `models/` and `compare/` calculators, `sitemap.xml`, `llms.txt`) and the published model intel feed (`site/intel/v1/models.json`).
- `docs/`: Markdown documentation (`rules.md`, `framework-recipes.md`, `production-recipes.md`).
- `schema/`: JSON schemas and validation contracts.
- `scripts/`: Schema validation, WASM build script, and Node.js unit tests for `site/`.
- `examples/`: Sample OTLP payloads, Kubernetes exporter manifest (`examples/k8s/`), and Grafana dashboard JSON (`examples/grafana/`).
- `sdks/`: Optional SDK integrations.

## Key Invariants

- **Single source of truth for model intel**: `site/intel/v1/models.json` is the canonical file. `cli/internal/intel/snapshot.v1.json` is gitignored and copied on the fly before Go/WASM builds (`cp site/intel/v1/models.json cli/internal/intel/snapshot.v1.json`).
- **Local-first & zero-payload boundary**: Never emit prompts, responses, or API keys in reports, logs, or error messages. `--offline` and `--intel <file>` must work with zero CLI network requests.
- **Keep tests decoupled from live intel**: Do not hard-code volatile model IDs from the daily snapshot in Go unit tests; use deterministic fixtures where possible.
- **File size**: Keep source files around 300–400 lines (hard cap 500 lines, excluding static data tables). Split tests by module.

## Verification

Run the checks relevant to what you changed:

```bash
# Go CLI (sync snapshot first)
cp site/intel/v1/models.json cli/internal/intel/snapshot.v1.json && cd cli && go test ./...

# Web calculators (Node.js)
node scripts/models_calculator.test.cjs && node scripts/compare_page.test.cjs
```
