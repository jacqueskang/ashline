# Contributing to Ashline

Thank you for your interest in contributing to Ashline!

## Design Principles

Please keep these invariants intact in all contributions:

- **Zero payload:** Never capture, store, log, or transmit prompts, responses, headers, or API keys.
- **Zero proxy:** Keep LLM calls going directly to the user's provider.
- **Local-first & minimal dependencies:** Prefer standard library solutions in both the Python SDK and Go CLI.
- **Fail-open:** Instrumentation or intel refresh failures must never break the host application or hide original exceptions.

## Local Development & Checks

Run these checks before opening a pull request. They mirror `.github/workflows/ci.yml`.

### Pre-commit Hook (Recommended)

Install the Python dev tools into `.venv` and enable the repository's versioned pre-commit hook (`.githooks/pre-commit`):

```bash
python3 -m venv .venv && .venv/bin/pip install jsonschema ruff mypy
git config core.hooksPath .githooks
```

The hook runs only the relevant checks for staged files (Python `ruff` / `mypy` / unit tests, schema validation, and Go `gofmt` / `go vet` / `go test`). To run all checks manually at any time:

```bash
ASHLINE_PRECOMMIT_ALL=1 .githooks/pre-commit
```

### 1. Schemas & Model Intelligence Snapshot

Requires Python 3.10+ and `jsonschema`:

```bash
pip install jsonschema
python3 scripts/validate_schema.py
```

### 2. Python SDK (`sdks/python/`)

Install development tools and run linting, formatting, type checking, and unit tests from the repository root:

```bash
pip install jsonschema ruff mypy

ruff check --config sdks/python/pyproject.toml sdks/python scripts/validate_schema.py
ruff format --check --config sdks/python/pyproject.toml sdks/python scripts/validate_schema.py
mypy --config-file sdks/python/pyproject.toml sdks/python/src
PYTHONPATH=sdks/python/src python3 -m unittest discover -s sdks/python/tests -v
```

### 3. Go CLI (`cli/`)

Requires Go 1.26+ (CI uses Go 1.27):

```bash
cd cli
test -z "$(gofmt -l .)"
go vet ./...
go test -race -v ./...
```

## Commit Convention

Use [Conventional Commits](https://www.conventionalcommits.org/) so release notes are generated cleanly by GoReleaser:

- `feat:` — new user-facing feature (e.g., `feat(cli): add focus export format`)
- `fix:` — bug fix
- `docs:` — documentation-only changes
- `test:` — adding or updating tests
- `refactor:` — internal code refactoring without behavior changes
- `chore:` — maintenance, tooling, or dependency updates
- `ci:` — GitHub Actions or workflow updates

## Pull Requests

1. Keep changes focused and small.
2. Add or update unit tests and schema fixtures when changing behavior.
3. Confirm that no prompts, responses, secrets, or personal data appear in code, tests, or fixtures.
4. For security-sensitive issues, follow [SECURITY.md](SECURITY.md) instead of opening a public issue or PR.
