"""Tests for daily UTC JSONL rotation and opt-in retention in Python exporter."""

from __future__ import annotations

import os
import tempfile
import unittest
from datetime import date
from pathlib import Path
from unittest import mock

import ashline
from _helpers import assert_valid_event, read_jsonl


def _emit_sample(
    *,
    model: str = "mistral-5-nano",
    exporter: str | None = None,
    log_path: str | os.PathLike[str] | None = None,
) -> None:
    ashline.record(
        provider="mistral",
        model=model,
        tokens_in=100,
        tokens_out=25,
        exporter=exporter,  # type: ignore[arg-type]
        log_path=log_path,
    )


class AshlineRotationTests(unittest.TestCase):
    def setUp(self) -> None:
        self._env_patch = mock.patch.dict(os.environ, {}, clear=False)
        self._env_patch.start()
        for key in (
            "ASHLINE_APP_ID",
            "ASHLINE_ENV",
            "ASHLINE_EXPORTER",
            "ASHLINE_LOG_PATH",
            "ASHLINE_ROTATE",
            "ASHLINE_RETENTION_DAYS",
        ):
            os.environ.pop(key, None)

        self._tmpdir = tempfile.TemporaryDirectory()
        self.root = Path(self._tmpdir.name)
        self._prev_cwd = Path.cwd()
        os.chdir(self.root)

    def tearDown(self) -> None:
        os.chdir(self._prev_cwd)
        self._tmpdir.cleanup()
        self._env_patch.stop()

    def test_default_writes_daily_utc_file(self) -> None:
        with mock.patch("ashline._exporter._utc_today", return_value=date(2026, 12, 23)):
            _emit_sample()

        daily = self.root / ".ashline" / "events-2026-12-23.jsonl"
        self.assertTrue(daily.exists(), f"expected {daily} to exist")
        events = read_jsonl(daily)
        self.assertEqual(len(events), 1)
        assert_valid_event(self, events[0])

    def test_explicit_file_path_is_backward_compatible_unless_rotate_daily(self) -> None:
        target = self.root / "custom" / "events.jsonl"
        with mock.patch("ashline._exporter._utc_today", return_value=date(2026, 12, 23)):
            _emit_sample(log_path=target)

        self.assertTrue(target.exists())
        self.assertEqual(len(read_jsonl(target)), 1)

        os.environ["ASHLINE_ROTATE"] = "daily"
        with mock.patch("ashline._exporter._utc_today", return_value=date(2026, 12, 23)):
            _emit_sample(log_path=target)

        rotated = self.root / "custom" / "events-2026-12-23.jsonl"
        self.assertTrue(rotated.exists())
        self.assertEqual(len(read_jsonl(rotated)), 1)

    def test_explicit_directory_writes_daily_file_and_rotate_none_uses_single_file(self) -> None:
        out_dir = self.root / "logs"
        out_dir.mkdir()
        with mock.patch("ashline._exporter._utc_today", return_value=date(2026, 12, 24)):
            _emit_sample(log_path=out_dir)

        daily = out_dir / "events-2026-12-24.jsonl"
        self.assertTrue(daily.exists())
        self.assertEqual(len(read_jsonl(daily)), 1)

        os.environ["ASHLINE_ROTATE"] = "none"
        _emit_sample()
        legacy = self.root / ".ashline" / "events.jsonl"
        self.assertTrue(legacy.exists())
        self.assertEqual(len(read_jsonl(legacy)), 1)

    def test_opt_in_retention_days_prunes_only_expired_daily_files(self) -> None:
        log_dir = self.root / ".ashline"
        log_dir.mkdir()
        keep_files = [
            log_dir / "events-2026-12-23.jsonl",
            log_dir / "events-2026-12-17.jsonl",  # day 7 of 7 (keep)
            log_dir / "events.jsonl",  # undated legacy (never delete)
            log_dir / "notes.txt",  # unrelated file (never delete)
        ]
        expired_file = log_dir / "events-2026-12-16.jsonl"  # day 8 (delete)
        for p in [*keep_files, expired_file]:
            p.write_text("", encoding="utf-8")

        os.environ["ASHLINE_RETENTION_DAYS"] = "7"
        with mock.patch("ashline._exporter._utc_today", return_value=date(2026, 12, 23)):
            _emit_sample()

        self.assertFalse(expired_file.exists())
        for p in keep_files:
            self.assertTrue(p.exists(), f"expected {p.name} to be preserved")

        # Invalid retention values warn once and do not break or delete anything.
        for bad in ("0", "-5", "abc"):
            os.environ["ASHLINE_RETENTION_DAYS"] = bad
            extra = log_dir / "events-2026-01-01.jsonl"
            extra.write_text("", encoding="utf-8")
            with self.assertLogs("ashline", level="WARNING"):
                with mock.patch("ashline._exporter._utc_today", return_value=date(2026, 12, 23)):
                    _emit_sample()
            self.assertTrue(extra.exists())
            extra.unlink()

    def test_retention_prunes_at_most_once_per_utc_day(self) -> None:
        from ashline._exporter import build_exporter

        os.environ["ASHLINE_RETENTION_DAYS"] = "7"
        with mock.patch("ashline._exporter._utc_today", return_value=date(2026, 12, 23)):
            exp = build_exporter()
            with mock.patch.object(exp, "_prune_expired") as prune_mock:
                ev = {
                    "schema_version": "1",
                    "event_id": "e1",
                    "ts": "2026-12-23T10:00:00Z",
                    "app_id": "app",
                    "provider": "mistral",
                    "model": "mistral-5-nano",
                    "tokens_in": 10,
                    "tokens_out": 5,
                }
                exp.emit(ev)
                exp.emit(ev)
                self.assertEqual(prune_mock.call_count, 1)
