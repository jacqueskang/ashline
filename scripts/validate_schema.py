#!/usr/bin/env python3
"""Validate schema/event.v1.json and its valid/invalid JSONL fixtures."""

from __future__ import annotations

import json
import sys
from pathlib import Path

from jsonschema import Draft202012Validator, FormatChecker

REPO_ROOT = Path(__file__).resolve().parent.parent
SCHEMA_PATH = REPO_ROOT / "schema" / "event.v1.json"
VALID_PATH = REPO_ROOT / "schema" / "examples" / "valid.jsonl"
INVALID_PATH = REPO_ROOT / "schema" / "examples" / "invalid.jsonl"


def load_jsonl(path: Path) -> list[tuple[int, object]]:
    records: list[tuple[int, object]] = []
    for lineno, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), start=1):
        line = raw.strip()
        if not line:
            continue
        records.append((lineno, json.loads(line)))
    return records


def main() -> int:
    schema = json.loads(SCHEMA_PATH.read_text(encoding="utf-8"))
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
            errors.append(
                f"{VALID_PATH.relative_to(REPO_ROOT)}:{lineno}: expected valid, got error(s): {details}"
            )

    invalid_records = load_jsonl(INVALID_PATH)
    if not invalid_records:
        errors.append(f"{INVALID_PATH.relative_to(REPO_ROOT)}: no example records found")
    for lineno, record in invalid_records:
        if validator.is_valid(record):
            errors.append(
                f"{INVALID_PATH.relative_to(REPO_ROOT)}:{lineno}: expected invalid, but passed validation"
            )

    if errors:
        for err in errors:
            print(f"FAIL: {err}", file=sys.stderr)
        return 1

    print(
        f"OK: {SCHEMA_PATH.relative_to(REPO_ROOT)} is valid Draft 2020-12 "
        f"({len(valid_records)} valid passed, {len(invalid_records)} invalid rejected)."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
