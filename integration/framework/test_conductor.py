#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import argparse
import json
import os
import random
import signal
import string
import sys
import threading
import time
import traceback
from collections.abc import Callable
from datetime import UTC, datetime
from enum import Enum, auto
from pathlib import Path
from types import FrameType

from pydantic import JsonValue

import synnax as sy
from framework import cores, failure_report, resources, run_dir, server_log, shards
from framework.config_client import ConfigClient, Sequence, TestDefinition
from framework.cores import Core
from framework.execution_client import ExecutionClient
from framework.log_client import LogClient, LogMode, SynnaxChannelSink
from framework.models import DEFAULT_OPTIONS, RunOptions, SynnaxConnection, Test
from framework.report_client import Progress, ReportClient
from framework.target_filter import TargetFilter, parse_target, split_csv
from framework.telemetry import TelemetryClient
from framework.test_case import TestCase
from x import is_ci, validate_and_sanitize_name


class _STATE(Enum):
    """Test conductor execution states."""

    INITIALIZING = auto()
    LOADING = auto()
    RUNNING = auto()
    CLEANUP = auto()
    ERROR = auto()
    SHUTDOWN = auto()
    COMPLETED = auto()


class _TestConductor:
    """Manages execution of test sequences with timeout monitoring and result
    collection.
    """

    def __init__(
        self,
        options: RunOptions,
        server_log_path: Path,
        name: str | None = None,
        synnax_connection: SynnaxConnection | None = None,
        cores_extra: int = 0,
        core_binary: Path | None = None,
        browsers: int | None = None,
        shard: shards.Shard | None = None,
    ) -> None:
        """
        Initialize test conductor with connection parameters.

        :param cores_extra: Cores to start beside the Core under test, from
            core_binary.
        :param browsers: Most Console tests that run at once. None means no limit.
        :param shard: The part of the loaded suite to run. None runs all of it.
        """

        # Generate or validate name
        if name is None:
            random_id = "".join(
                random.choices(string.ascii_lowercase + string.digits, k=6)
            )
            self.name = self.__class__.__name__.lower() + "_" + random_id
        else:
            self.name = validate_and_sanitize_name(str(name).lower())

        # Establish the run directory before anything else writes artifacts.
        # Capture the server log's current size so that the run-scoped slice
        # at exit doesn't include lines from prior server sessions.
        self.run_dir = run_dir.create(self.name)
        self.started_at = time.time()
        self._server_log_path = server_log_path
        self._server_log_start_offset = server_log.current_offset(server_log_path)

        # Use provided connection or create default
        if synnax_connection is None:
            self.synnax_connection = SynnaxConnection()
        else:
            self.synnax_connection = synnax_connection

        # Initialize client
        try:
            self.client = self.synnax_connection.create_client()
        except Exception as e:
            raise RuntimeError("Failed to initialize client") from e

        self.log_client = LogClient(
            name=self.name,
            mode=LogMode.REALTIME,
            persistent_sinks=[
                SynnaxChannelSink(client=self.client, channel_name=f"{self.name}_log"),
            ],
        )

        # Initialize range
        self.range: sy.Range | None = None
        try:
            self.range = self.client.ranges.create(
                name=self.name,
                time_range=sy.TimeRange(start=sy.Timestamp.now(), end=sy.Timestamp.MAX),
            )
        except Exception as e:
            raise RuntimeError("Failed to create range") from e

        self.config_client = ConfigClient(log=self.log)
        self._shard = shard
        self._cores = cores_extra + 1
        self._browsers = browsers

        self.state = _STATE.INITIALIZING
        self.test_definitions: list[TestDefinition] = []
        self.sequences: list[Sequence] = []
        self.should_stop = False
        self.status_callbacks: list[Callable[[Test], None]] = []
        self.tests: list[Test] = []
        self.tests_lock = threading.Lock()
        self.active_tests: list[
            tuple[TestDefinition, TestCase, sy.Range | None, threading.Thread]
        ] = []
        self.active_tests_lock = threading.Lock()

        self.telemetry_client = TelemetryClient(
            client=self.client,
            name=self.name,
            get_state=lambda: self.state,
            get_should_stop=lambda: self.should_stop,
        )

        self.report_client = ReportClient(
            tests=self.tests,
            tests_lock=self.tests_lock,
            test_definitions=self.test_definitions,
            active_tests=self.active_tests,
            active_tests_lock=self.active_tests_lock,
            log=self.log,
        )

        # main stops these Cores only once this returns, so no step after them can
        # fail.
        self.core_processes: list[cores.Process] = []
        if cores_extra > 0:
            if core_binary is None:
                raise ValueError("--cores above 1 needs --core-binary")
            self.log(f"Starting {cores_extra} more Cores from {core_binary}")
            self.core_processes = cores.start(
                binary=core_binary,
                first=self.synnax_connection,
                count=cores_extra,
                log_dir=self.run_dir / "cores",
            )
        first = Core(connection=self.synnax_connection, log_path=server_log_path)

        self.execution_client = ExecutionClient(
            config_client=self.config_client,
            cores=[first, *(p.core for p in self.core_processes)],
            resources=resources.Resources({resources.BROWSER: browsers}),
            options=options,
            run_dir=self.run_dir,
            client=self.client,
            conductor_range=self.range,
            tests=self.tests,
            tests_lock=self.tests_lock,
            active_tests=self.active_tests,
            active_tests_lock=self.active_tests_lock,
            log=self.log,
            on_status_change=self._notify_status_change,
            on_test_ran=self.telemetry_client.increment_tests_ran,
        )

        signal.signal(signal.SIGINT, self._signal_handler)
        signal.signal(signal.SIGTERM, self._signal_handler)

        self.telemetry_client.start()
        sy.sleep(1)

    def log(self, message: str, *, use_name: bool = True) -> None:
        """Log message with real-time output."""
        if use_name:
            self.log_client.info(message)
        else:
            self.log_client.raw(message)

    def load(self, target_filter: TargetFilter) -> None:
        """Load test sequences using the config client."""
        self.state = _STATE.LOADING
        sequences, new_defs = self.config_client.load(target_filter)
        if self._shard is not None:
            sequences = shards.select(
                sequences,
                self._shard,
                durations=shards.load_durations(),
                resources_of=self.config_client.resources_of,
                cores=self._cores,
                browsers=self._browsers,
            )
            new_defs = [t for s in sequences for t in s.tests]
            self.log(
                f"Shard {self._shard}: {len(new_defs)} tests across "
                f"{len(sequences)} sequences"
            )
        self.sequences = sequences
        self.test_definitions.clear()
        self.test_definitions.extend(new_defs)
        self.telemetry_client.set_test_case_count(len(self.test_definitions))

    def run_sequence(self) -> list[Test]:
        """Execute all tests in the loaded sequence."""
        if not self.test_definitions:
            raise ValueError("No test sequence loaded. Call load() first.")

        self.state = _STATE.RUNNING
        self.tests.clear()
        self.execution_client.run(self.sequences)
        self._print_summary()
        return self.tests

    def wait_for_completion(self) -> None:
        """Wait for all async processes to complete."""
        self.state = _STATE.COMPLETED
        self.execution_client.should_stop = True
        self.should_stop = True

        if not self.telemetry_client.stop():
            self.log("Warning: telemetry thread did not stop within timeout")

    def shutdown(self) -> None:
        """Gracefully shutdown the test conductor and all its processes."""
        self.log("\nShut down initiated...")
        self.state = _STATE.SHUTDOWN
        self.should_stop = True

        self.execution_client.stop()
        self.wait_for_completion()

        self.stop_cores()
        self.log("Shutdown complete\n")
        self.log_client.close()

    def stop_cores(self) -> None:
        """Stops the Cores the conductor started."""
        cores.stop(self.core_processes)
        self.core_processes = []

    def add_status_callback(self, callback: Callable[[Test], None]) -> None:
        """Add a callback function to be called when test status changes."""
        self.status_callbacks.append(callback)

    def _notify_status_change(self, result: Test) -> None:
        """Notify all registered callbacks about status changes."""
        for callback in self.status_callbacks:
            try:
                callback(result)
            except Exception as e:
                self.log(f"Error in status callback: {e}")

    def stop_sequence(self) -> None:
        """Stop the entire test sequence execution."""
        self.execution_client.stop()
        self.should_stop = True
        self.telemetry_client.stop()

    @property
    def is_running(self) -> bool:
        return self.execution_client.is_running

    def get_current_status(self) -> Progress:
        return self.report_client.get_current_status(
            is_running=self.execution_client.is_running
        )

    def _get_test_statistics(self) -> dict[str, int]:
        return self.report_client.get_statistics()

    def _print_summary(self) -> None:
        self.report_client.print_summary(self.range)

    def _signal_handler(self, signal_num: int, frame: FrameType | None = None) -> None:
        """Handle system signals for graceful shutdown."""
        self.log(f"Received signal {signal_num}. Stopping test execution...")
        self.shutdown()
        sys.exit(1)

    def finalize_bundle(self) -> None:
        """Write the run-scoped server log slice, summary.json, and README.

        Called at exit regardless of pass/fail; the bundle is the single
        artifact local devs and CI both consume to debug failures.
        """
        try:
            server_log.copy_range(
                self._server_log_path,
                self.run_dir / "server.log",
                start=self._server_log_start_offset,
            )
        except Exception as e:
            self.log(f"Warning: failed to capture server log: {e}")
        try:
            self._write_summary()
        except Exception as e:
            self.log(f"Warning: failed to write summary.json: {e}")
        try:
            (self.run_dir / "README.md").write_text(_BUNDLE_README, encoding="utf-8")
        except Exception as e:
            self.log(f"Warning: failed to write README.md: {e}")
        report_path = failure_report.safe_render(self.run_dir, tests=self.tests)
        if report_path is not None:
            self.log(f"→ failure report: {report_path}")

    def _write_summary(self) -> None:
        ended_at = time.time()
        stats = self.report_client.get_statistics() if self.tests else {}
        tests_json: list[JsonValue] = [
            {
                "case": t.test_name,
                "name": t.name,
                "status": t.status.name,
                "started_at": _iso(t.started_at),
                "ended_at": _iso(t.ended_at),
                "duration_s": _duration(t.started_at, t.ended_at),
                "core": t.core,
                "error_message": t.error_message,
                "skip_reason": t.skip_reason,
                "metrics": dict(t.metrics),
                "bundle_dir": (
                    os.path.relpath(t.bundle_dir, str(self.run_dir))
                    if t.bundle_dir
                    else None
                ),
            }
            for t in self.tests
        ]
        summary = {
            "run": {
                "name": self.name,
                "started_at": _iso(self.started_at),
                "ended_at": _iso(ended_at),
                "duration_s": _duration(self.started_at, ended_at),
                **{
                    k: v
                    for k, v in stats.items()
                    if k
                    in (
                        "total",
                        "total_passed",
                        "total_failed",
                        "passed",
                        "failed",
                        "flaky",
                        "skipped",
                        "timeout",
                        "killed",
                    )
                },
            },
            "tests": tests_json,
        }
        (self.run_dir / "summary.json").write_text(
            json.dumps(summary, indent=2) + "\n", encoding="utf-8"
        )


def _iso(ts: float | None) -> str | None:
    if ts is None:
        return None
    return datetime.fromtimestamp(ts, tz=UTC).strftime("%Y-%m-%dT%H:%M:%SZ")


def _duration(start: float | None, end: float | None) -> float | None:
    if start is None or end is None:
        return None
    return round(end - start, 3)


_BUNDLE_README = """\
# Synnax Integration Test Debug Bundle

This directory contains everything needed to debug a failed `uv run tc` run.
The layout and inspection workflow are identical between local dev and CI.

## Triage order

1. **Read `all-failures.md`** (only present when there were failures). One
   markdown file that consolidates every failure: error, Python traceback,
   source snippet around the failing line, last actions from the trace,
   browser console errors, network failures, and tail of the server log slice.
   This is the LLM-friendly entry point. Read it first.
2. **Cross-reference `summary.json`** for run-level stats and per-test paths.
   ```bash
   jq '.tests[] | select(.status | IN("FAILED", "TIMEOUT", "KILLED"))' summary.json
   ```
3. **Drill into `tests/<case>/`** for the raw artifacts behind a section:
   - `trace.zip` -> full Playwright trace (only on FAILED/TIMEOUT/KILLED)
   - `server.log` -> server log sliced to this test's wall-clock window
   - `*.png`, `*.json`, `*.csv` -> screenshots and exports the test produced
4. **Open the trace shell-first** when `all-failures.md` doesn't pinpoint it:
   ```bash
   pnpm dlx --package @playwright/test playwright trace open tests/<case>/trace.zip
   pnpm dlx --package @playwright/test playwright trace actions --errors-only
   pnpm dlx --package @playwright/test playwright trace action <id>
   pnpm dlx --package @playwright/test playwright trace requests --failed
   pnpm dlx --package @playwright/test playwright trace close
   ```

## Detailed workflow

See the `synnax-integration-debug` skill
(`.agents/skills/synnax-integration-debug/SKILL.md` in the repo) for the full command
cheatsheet, common gotchas, and triage heuristics.

## Bundle was generated by

`uv run tc` writing this directory at conductor exit. The breadcrumb line
`→ bundle: <path>` in conductor stdout points here.
"""


def _monitor_test_execution(conductor: _TestConductor) -> None:
    """Monitor test execution and provide status updates."""
    while conductor.is_running:
        status = conductor.get_current_status()
        conductor.log(
            f"Status: {status['completed_tests']}/{status['total_tests']} tests "
            "completed"
        )
        if status["active_tests"]:
            for test in status["active_tests"]:
                conductor.log(
                    f"Running: {test['name']} (elapsed: {test['elapsed_time']:.1f}s)"
                )
        sy.sleep(1)


def _positive(value: str) -> int:
    try:
        number = int(value)
    except ValueError:
        raise argparse.ArgumentTypeError(f"{value!r} is not a number") from None
    if number < 1:
        raise argparse.ArgumentTypeError(f"{value} is not at least 1")
    return number


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    """Parses the conductor's command line, or sys.argv when argv is None."""
    parser = argparse.ArgumentParser(
        description="Run test sequences",
        epilog="""
1-part path — run all tests in a file:
  uv run tc console                 all tests from console_tests.json
  uv run tc driver                  all tests from driver_tests.json

2-part path — file + case substring filter:
  uv run tc driver/modbus           driver_tests.json, cases matching "modbus"
  uv run tc console/label           console_tests.json, cases matching "label"
  uv run tc arc/lifecycle           arc_tests.json, cases matching "lifecycle"

3-part path — file + sequence filter + case filter:
  uv run tc console/channel/calc    sequence matching "channel", cases matching "calc"
  uv run tc arc/simple/...          sequence matching "simple", all cases

-f flag — case filter (global or combined with a target):
  uv run tc -f modbus               all *_tests.json, cases matching "modbus"
  uv run tc -f channel              all *_tests.json, cases matching "channel"
  uv run tc driver -f modbus        driver_tests.json, cases matching "modbus"

  -f matches against both the case path and the class name, so
  you can filter into individual test classes within a file:
  uv run tc driver/ni -f Scaled     only NIAnalogReadScaled from ni_read.py

... wildcard — means "no filter" at that position:
  uv run tc console/...             same as just "console"
  uv run tc console/.../calc        sequence=all, case="calc"

All matching is case-insensitive substring.
        """,
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "target",
        nargs="?",
        default=None,
        help="Target path (e.g., console/general/...)",
    )
    parser.add_argument("--name", default="tc", help="Test conductor name")
    parser.add_argument("--server", default="localhost", help="Synnax server address")
    parser.add_argument("--port", type=int, default=9090, help="Synnax server port")
    parser.add_argument("--username", default="synnax", help="Synnax username")
    parser.add_argument("--password", default="seldon", help="Synnax password")
    parser.add_argument("--secure", action="store_true", help="Use secure connection")
    parser.add_argument("--ca-cert", help="CA certificate that signs the Core's cert")
    parser.add_argument(
        "--filter",
        "-f",
        help=(
            "Filter tests by case path substring. Without a target, searches all "
            "*_tests.json. With a target, narrows results within that target."
        ),
    )
    parser.add_argument(
        "--exclude",
        "-x",
        help="Exclude tests whose name matches this substring.",
    )
    parser.add_argument(
        "--headed",
        action="store_true",
        help="Run Playwright Console tests in headed mode",
    )
    parser.add_argument(
        "--slow-mo",
        type=int,
        default=0,
        metavar="MS",
        help="Delay each Playwright action by MS milliseconds",
    )
    parser.add_argument(
        "--driver",
        "-d",
        help="Driver rack name to use for driver tests",
    )
    parser.add_argument(
        "--logs",
        action="store_true",
        help=("Stream test case logs as they happen instead of only after a failure"),
    )
    parser.add_argument(
        "--cores",
        type=_positive,
        default=1,
        help=(
            "Run sequences on this many Cores at once. The conductor starts the Cores "
            "past the first on the ports after --port, from --core-binary."
        ),
    )
    parser.add_argument(
        "--core-binary",
        type=Path,
        help="Core binary that starts the Cores that --cores adds and the Cores of "
        "tests that restart one",
    )
    parser.add_argument(
        "--driver-binary",
        type=Path,
        help="Standalone Driver binary for tests that restart a Core under a Driver",
    )
    parser.add_argument(
        "--release-driver-binary",
        type=Path,
        help="Driver binary stamped with the latest release minor",
    )
    parser.add_argument(
        "--next-core-binary",
        type=Path,
        help="Core binary stamped one minor above --release-driver-binary",
    )
    parser.add_argument(
        "--browsers",
        type=_positive,
        help="Most Console tests that run at once (default: no limit)",
    )
    parser.add_argument(
        "--shard",
        type=shards.parse,
        help="Run part index of count of the suite, as index/count. Give each part "
        "the same other flags.",
    )

    return parser.parse_args(argv)


def run_options(args: argparse.Namespace) -> RunOptions:
    """Returns the options that test cases read from the parsed command line."""
    return RunOptions(
        logs_streamed=args.logs,
        headed=args.headed,
        slow_mo=args.slow_mo,
        driver_rack=args.driver or DEFAULT_OPTIONS.driver_rack,
        core_binary=args.core_binary,
        driver_binary=args.driver_binary,
        release_driver_binary=args.release_driver_binary,
        next_core_binary=args.next_core_binary,
    )


def target_filter(args: argparse.Namespace) -> TargetFilter:
    """Returns the filter of the tests that the parsed command line selects."""
    selected = parse_target(args.target) if args.target else TargetFilter()
    if args.filter:
        selected.flag_filter = split_csv(args.filter)
    if args.exclude:
        selected.exclude = split_csv(args.exclude)
    return selected


def main() -> None:
    """Main entry point for the test conductor."""
    args = parse_args()
    if is_ci() and hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(line_buffering=True)
    options = run_options(args)
    server_log_path = Path(os.environ.get("SYNNAX_SERVER_LOG", server_log.DEFAULT_PATH))

    connection = SynnaxConnection(
        server_address=args.server,
        port=args.port,
        username=args.username,
        password=args.password,
        secure=args.secure,
        ca_cert=args.ca_cert,
    )

    conductor = _TestConductor(
        options=options,
        server_log_path=server_log_path,
        name=args.name,
        synnax_connection=connection,
        cores_extra=args.cores - 1,
        core_binary=args.core_binary,
        browsers=args.browsers,
        shard=args.shard,
    )

    try:
        conductor.load(target_filter(args))
        conductor.run_sequence()
        conductor.wait_for_completion()

    except KeyboardInterrupt:
        conductor.log("Keyboard interrupt received. Shutting down gracefully...")
        conductor.shutdown()
    except Exception as e:
        # os._exit in finally skips Python's traceback, so log the chain here.
        conductor.log("Error occurred:\n" + "".join(traceback.format_exception(e)))
        conductor.shutdown()
        raise
    finally:
        # Update conductor range end time
        if conductor.range is not None:
            try:
                conductor.client.ranges.set_end(conductor.range.key, sy.Timestamp.now())
            except Exception as e:
                conductor.log(f"Warning: Failed to finalize conductor range: {e}")

        conductor.stop_cores()
        conductor.finalize_bundle()

        conductor.log("Fin.")
        if hasattr(conductor, "tests") and conductor.tests:
            stats = conductor._get_test_statistics()

            if stats["total_failed"] > 0:
                conductor.log(
                    "\nExiting with failure code due to "
                    f"{stats['total_failed']}/{stats['total']} failed tests"
                )
                conductor.log(f"→ bundle: {conductor.run_dir}")
                os._exit(1)
            else:
                conductor.log(
                    f"\nAll {stats['total']} tests passed successfully",
                    use_name=False,
                )
                conductor.log(f"→ bundle: {conductor.run_dir}")
                os._exit(0)
        else:
            conductor.log("\nNo test results available")
            conductor.log(f"→ bundle: {conductor.run_dir}")
            os._exit(1)


if __name__ == "__main__":
    main()
