#!/usr/bin/env python3
"""Validate Ashline JSON Schemas, event JSONL fixtures, and model intel snapshots."""

from __future__ import annotations

import json
import sys
from pathlib import Path
from typing import Any

from jsonschema import Draft202012Validator, FormatChecker

REPO_ROOT = Path(__file__).resolve().parent.parent
EVENT_SCHEMA_PATH = REPO_ROOT / "schema" / "event.v1.json"
VALID_PATH = REPO_ROOT / "schema" / "examples" / "valid.jsonl"
INVALID_PATH = REPO_ROOT / "schema" / "examples" / "invalid.jsonl"
INTEL_SCHEMA_PATH = REPO_ROOT / "schema" / "intel.v1.json"
INTEL_PACK_PATHS = (
    REPO_ROOT / "cli" / "internal" / "intel" / "snapshot.v1.json",
    REPO_ROOT / "docs" / "intel" / "v1" / "models.json",
)
DEMO_PATH = REPO_ROOT / "examples" / "demo.jsonl"


def load_jsonl(path: Path) -> list[tuple[int, object]]:
    records: list[tuple[int, object]] = []
    for lineno, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), start=1):
        line = raw.strip()
        if not line:
            continue
        records.append((lineno, json.loads(line)))
    return records


def validate_event_schema() -> tuple[list[str], str]:
    schema = json.loads(EVENT_SCHEMA_PATH.read_text(encoding="utf-8"))
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema, format_checker=FormatChecker())

    errors: list[str] = []

    valid_records = load_jsonl(VALID_PATH)
    if not valid_records:
        errors.append(f"{VALID_PATH.relative_to(REPO_ROOT)}: no example records found")
    for lineno, record in valid_records:
        validation_errors = sorted(validator.iter_errors(record), key=lambda e: list(e.path))
        if validation_errors:
            details = "; ".join(e.message for e in validation_errors)
            rel = VALID_PATH.relative_to(REPO_ROOT)
            errors.append(f"{rel}:{lineno}: expected valid, got error(s): {details}")

    invalid_records = load_jsonl(INVALID_PATH)
    if not invalid_records:
        errors.append(f"{INVALID_PATH.relative_to(REPO_ROOT)}: no example records found")
    for lineno, record in invalid_records:
        if validator.is_valid(record):
            rel = INVALID_PATH.relative_to(REPO_ROOT)
            errors.append(f"{rel}:{lineno}: expected invalid, but passed validation")

    demo_records = load_jsonl(DEMO_PATH)
    if not demo_records:
        errors.append(f"{DEMO_PATH.relative_to(REPO_ROOT)}: no demo records found")
    for lineno, record in demo_records:
        validation_errors = sorted(validator.iter_errors(record), key=lambda e: list(e.path))
        if validation_errors:
            details = "; ".join(e.message for e in validation_errors)
            rel = DEMO_PATH.relative_to(REPO_ROOT)
            errors.append(f"{rel}:{lineno}: expected valid, got error(s): {details}")

    summary = (
        f"OK: {EVENT_SCHEMA_PATH.relative_to(REPO_ROOT)} is valid Draft 2020-12 "
        f"({len(valid_records)} valid passed, {len(invalid_records)} invalid rejected, "
        f"{len(demo_records)} demo events passed)."
    )
    return errors, summary


def validate_intel_schema() -> tuple[list[str], str]:
    schema = json.loads(INTEL_SCHEMA_PATH.read_text(encoding="utf-8"))
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema, format_checker=FormatChecker())

    errors: list[str] = []
    summaries: list[str] = []

    for pack_path in INTEL_PACK_PATHS:
        pack: Any = json.loads(pack_path.read_text(encoding="utf-8"))
        rel_pack = pack_path.relative_to(REPO_ROOT)

        validation_errors = sorted(validator.iter_errors(pack), key=lambda e: list(e.path))
        for err in validation_errors:
            path = ".".join(str(part) for part in err.path) or "<root>"
            errors.append(f"{rel_pack}:{path}: {err.message}")

        model_count = 0
        if not validation_errors and isinstance(pack, dict):
            models: dict[str, Any] = pack["models"]
            model_count = len(models)
            for model_id, spec in models.items():
                replacement = spec.get("lossless_replacement")
                if replacement is not None and replacement not in models:
                    errors.append(
                        f"{rel_pack}:models.{model_id}.lossless_replacement: "
                        f"unknown model {replacement!r}"
                    )
                for candidate in spec.get("downgrade_candidates", []):
                    if candidate not in models:
                        errors.append(
                            f"{rel_pack}:models.{model_id}.downgrade_candidates: "
                            f"unknown model {candidate!r}"
                        )
        summaries.append(f"{rel_pack}: {model_count} models validated")

    summary = (
        f"OK: {INTEL_SCHEMA_PATH.relative_to(REPO_ROOT)} is valid Draft 2020-12 "
        f"({'; '.join(summaries)})."
    )
    return errors, summary


def main() -> int:
    event_errors, event_summary = validate_event_schema()
    intel_errors, intel_summary = validate_intel_schema()
    errors = [*event_errors, *intel_errors]

    if errors:
        for err in errors:
            print(f"FAIL: {err}", file=sys.stderr)
        return 1

    print(event_summary)
    print(intel_summary)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
