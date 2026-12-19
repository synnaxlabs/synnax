#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading

import synnax as sy
from framework.models import STATUS, SYMBOLS, Log, Test


class ReportClient:
    """Collects test statistics and prints execution summaries."""

    def __init__(
        self,
        *,
        tests: list[Test],
        tests_lock: threading.Lock,
        log: Log,
    ) -> None:
        self._tests = tests
        self._tests_lock = tests_lock
        self._log = log

    def get_statistics(self) -> dict[str, int]:
        """Calculate and return test execution statistics."""
        with self._tests_lock:
            if not self._tests:
                return {
                    "total": 0,
                    "passed": 0,
                    "flaky": 0,
                    "skipped": 0,
                    "failed": 0,
                    "killed": 0,
                    "timeout": 0,
                    "total_failed": 0,
                }

            passed = sum(1 for r in self._tests if r.status == STATUS.PASSED)
            flaky = sum(1 for r in self._tests if r.status == STATUS.FLAKY)
            skipped = sum(1 for r in self._tests if r.status == STATUS.SKIPPED)
            failed = sum(1 for r in self._tests if r.status == STATUS.FAILED)
            killed = sum(1 for r in self._tests if r.status == STATUS.KILLED)
            timeout = sum(1 for r in self._tests if r.status == STATUS.TIMEOUT)
            total_failed = failed + killed + timeout

            return {
                "total": len(self._tests),
                "passed": passed,
                "flaky": flaky,
                "skipped": skipped,
                "failed": failed,
                "killed": killed,
                "timeout": timeout,
                "total_failed": total_failed,
            }

    def print_summary(self, conductor_range: sy.Range | None) -> None:
        """Print a summary of test execution results."""
        with self._tests_lock:
            if not self._tests:
                return
            tests_snapshot = list(self._tests)

        stats = self.get_statistics()

        self._log("\n" + "=" * 60, use_name=False)
        for test in tests_snapshot:
            if test.range is not None and test.range.time_range.end != sy.Timestamp.MAX:
                duration = (
                    test.range.time_range.end - test.range.time_range.start
                ) / sy.TimeSpan.SECOND
                duration_str = f" ({duration:.1f}s)"
            else:
                duration_str = ""

            status_symbol = SYMBOLS.get_symbol(test.status)
            case_parts = str(test).split("/")
            display_name = (
                "/".join(case_parts[1:]) if len(case_parts) > 1 else str(test)
            )
            self._log(f"{status_symbol} {display_name}{duration_str}", use_name=False)
            if test.skip_reason:
                self._log(f"SKIPPED: {test.skip_reason}", use_name=False)
            if test.error_message:
                self._log(f"ERROR: {test.error_message}")

        self._log("=" * 60, use_name=False)
        self._log("TEST EXECUTION SUMMARY", use_name=False)

        self._log("=" * 60, use_name=False)
        self._log(f"Total tests: {stats['total']}", use_name=False)
        if conductor_range is not None:
            test_time_secs = (
                sy.Timestamp.now() - conductor_range.time_range.start
            ) / sy.TimeSpan.SECOND
            minutes = int(test_time_secs // 60)
            seconds = int(test_time_secs % 60)
            self._log(f"Total time: {minutes}m {seconds}s", use_name=False)
        self._log(f"Passed: {stats['passed']}", use_name=False)
        if stats["flaky"] > 0:
            self._log(f"Flaky: {stats['flaky']} (passed on retry)", use_name=False)
        if stats["skipped"] > 0:
            self._log(f"Skipped: {stats['skipped']}", use_name=False)
        self._log(
            f"Failed: {stats['total_failed']} "
            f"(includes {stats['failed']} failed, "
            f"{stats['killed']} killed, {stats['timeout']} timeout)",
            use_name=False,
        )
        self._log("=" * 60, use_name=False)
        self._log("\n", use_name=False)
