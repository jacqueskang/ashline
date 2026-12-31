#!/usr/bin/env python3
"""Validate the published model intelligence snapshot and its references."""

from __future__ import annotations

import json
import sys
from pathlib import Path

from jsonschema import Draft202012Validator, FormatChecker

REPO_ROOT = Path(__file__).resolve().parent.parent
INTEL_SCHEMA_PATH = REPO_ROOT / "schema" / "intel.v1.json"
INTEL_PACK_PATH = REPO_ROOT / "site" / "intel" / "v1" / "models.json"


def validate_intel_schema() -> tuple[list[str], str]:
    schema = json.loads(INTEL_SCHEMA_PATH.read_text(encoding="utf-8"))
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema, format_checker=FormatChecker())

    pack = json.loads(INTEL_PACK_PATH.read_text(encoding="utf-8"))
    rel_pack = INTEL_PACK_PATH.relative_to(REPO_ROOT)
    validation_errors = sorted(validator.iter_errors(pack), key=lambda err: err.json_path)
    if validation_errors:
        return [f"{rel_pack}:{err.json_path}: {err.message}" for err in validation_errors], ""

    errors: list[str] = []
    models = pack["models"]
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

    summary = (
        f"OK: {INTEL_SCHEMA_PATH.relative_to(REPO_ROOT)} is valid Draft 2020-12 "
        f"({rel_pack}: {len(models)} models validated)."
    )
    return errors, summary


def main() -> int:
    errors, summary = validate_intel_schema()
    if errors:
        for err in errors:
            print(f"FAIL: {err}", file=sys.stderr)
        return 1

    print(summary)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
