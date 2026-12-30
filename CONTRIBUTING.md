# Contributing to Ashline

Thank you for your interest in contributing to Ashline!

## Design Principles

- Keep the CLI outside the model request path and analyze usage locally.
- Map allowlisted OpenTelemetry GenAI attributes to the internal usage record. Keep message content, tool definitions, headers, and credentials out of reports and diagnostics.
- Measure the calls represented by the input spans and make usage gaps visible.

## Local Development & Checks

Enable the versioned pre-commit hook and install the model schema validator:

```bash
python3 -m venv .venv
.venv/bin/pip install jsonschema
git config core.hooksPath .githooks
python3 scripts/validate_schema.py
```

Run the Go and website checks:

```bash
(cd cli && go vet ./... && go test -race ./...)
node scripts/models_calculator.test.cjs
node scripts/compare_page.test.cjs
```

Use the [OpenAI and Anthropic fixture generator](examples/generate-otel-fixtures.py) when updating producer coverage. Keep fixtures free of real prompts, credentials, and customer data.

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
