#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import re
from pathlib import Path

from failure_log import FailedTest, flaky, read

ROOT = Path(__file__).resolve().parents[3]
FLAKES = json.loads((ROOT / ".github" / "flakes.json").read_text())
FIXTURES = Path(__file__).resolve().parent / "fixtures" / "failure_log"
# Enough lines to push a line out of the 10 kept before an error.
FILLER = ["filler"] * 20

# The texts that GitHub and the tools print, as they show in job logs and annotations.
LOST = (
    "The self-hosted runner: host-agent-1-r3 lost communication with the server. Verify"
    " the machine is running and has a healthy network connection."
)
SHUTDOWN = (
    "2026-12-07T10:00:00.0000000Z ##[error]The runner has received a shutdown signal."
    " This can happen when the runner service is stopped."
)
OOM = (
    "2026-12-07T10:00:00.0000000Z FATAL ERROR: Reached heap limit Allocation failed -"
    " JavaScript heap out of memory\n"
    "2026-12-07T10:00:01.0000000Z ##[error]Process completed with exit code 134."
)
REGISTRY = (
    "2026-12-07T10:00:00.0000000Z Error response from daemon: Head"
    ' "https://ghcr.io/v2/synnaxlabs/synnax/manifests/latest": denied: denied\n'
    "2026-12-07T10:00:01.0000000Z ##[error]Process completed with exit code 1."
)
REGISTRY_TIMEOUT = (
    "2026-12-22T21:01:10.0000000Z #16 ERROR: failed to push"
    " ghcr.io/synnaxlabs/synnax:src-80756a27: failed to authorize: DeadlineExceeded:"
    " context deadline exceeded\n"
    "2026-12-22T21:01:10.0000000Z ##[error]buildx failed with: failed to build: failed"
    " to solve: DeadlineExceeded: context deadline exceeded"
)
RATE_LIMIT = (
    "2026-12-07T10:00:00.0000000Z gh: API rate limit exceeded for installation ID 1."
    " (HTTP 403)\n"
    "2026-12-07T10:00:01.0000000Z ##[error]Process completed with exit code 1."
)
NETWORK = (
    "2026-12-07T10:00:00.0000000Z curl: (6) Could not resolve host: proxy.golang.org\n"
    "2026-12-07T10:00:01.0000000Z ##[error]Process completed with exit code 6."
)
JOB_TIMEOUT = "The job has exceeded the maximum execution time of 30m0s"
GO_TEST = (
    "--- FAIL: TestHTTPStream (3.02s)\n"
    "    --- FAIL: TestHTTPStream/write_deadline (1.00s)\n"
    "FAIL\tgithub.com/synnaxlabs/freighter/http\t3.511s\n"
)
BAZEL_GTEST = (
    "[  FAILED  ] ModbusDevice.CountsRequestsOfEachUnit (5012 ms)\n"
    "[  FAILED  ] 1 test, listed below:\n"
    "[  FAILED  ] ModbusDevice.CountsRequestsOfEachUnit\n"
    "//driver/modbus/device:device_test                FAILED in 7.1s\n"
)
VITEST_SUITE = (
    " FAIL   client  src/framer/streamer.spec.ts [ src/framer/streamer.spec.ts ]\n"
    "Error: Cannot find module './streamer'\n"
    "##[error]command (/home/runner/work/synnax/synnax/client/ts) pnpm run test"
    " exited (1)\n"
)
BAZEL = "//driver/task:manager_test                FAILED in 12.4s\n"
BAZEL_TIMEOUT = "//driver/task:manager_test               TIMEOUT in 315.0s\n"
# One target printed a GoogleTest name, and the other crashed without one.
BAZEL_CRASH = (
    "[  FAILED  ] ModbusDevice.CountsRequestsOfEachUnit (5012 ms)\n"
    "//driver/modbus/device:device_test                FAILED in 7.1s\n"
    "//driver/rack:state_test                          FAILED in 0.4s\n"
)
GTEST_PARAM = (
    "[  FAILED  ] Units/DeviceTest.Reads/0, where GetParam() = 1 (12 ms)\n"
    "//driver/modbus/device:device_test                FAILED in 7.1s\n"
)
PYTEST_IDS = (
    "FAILED tests/test_telem.py::TestTimeStamp::test_add[stamp + stamp] - Assertion\n"
    "FAILED tests/test_telem.py::TestTimeStamp::test_sub[span - stamp] - Assertion\n"
)
VITEST_BROWSER = (
    " FAIL   chromium (chromium)  src/framer/streamer.spec.ts > Streamer > closes\n"
    "##[error]command (/home/runner/work/synnax/synnax/client/ts) pnpm run test"
    " exited (1)\n"
)
RULE = "=" * 60
CONDUCTOR = (
    f"{RULE}\n✅ task/modbus_write (8.0s)\n⏰ task/modbus_read (120.0s)\n"
    f"💀 arc/control (3.1s)\n{RULE}\nTEST EXECUTION SUMMARY\n{RULE}\n"
)
# The copyright check prints this when it fails.
COPYRIGHT = (
    "❌ 12 file(s) missing copyright header:\n  - x/go/a.go\n"
    "##[error]Process completed with exit code 1.\n"
)
GO_DISK = (
    "go: write /tmp/go-build123/b001/exe/a.out: no space left on device\n"
    "##[error]Process completed with exit code 1.\n"
)
FAULT_SPEC = (
    "  [FAIL] Fault FS Should write the bytes that fit and fail with ENOSPC\n"
    "  /home/runner/work/synnax/synnax/x/go/io/fs/testutil/fault/disk_test.go:41\n"
    "  write: no space left on device\n"
)


def fixture(name: str) -> str:
    return (FIXTURES / f"{name}.txt").read_text()


def keys(log: str) -> list[str]:
    return [t.key() for t in read(log).tests]


class TestRead:
    """Reads the recorded logs of real failed jobs in Nightly and the merge queue."""

    def test_should_name_the_file_and_spec_of_a_ginkgo_failure_on_windows(
        self,
    ) -> None:
        verdict = read(fixture("ginkgo"))
        assert verdict.kind == "tests"
        assert keys(fixture("ginkgo")) == [
            "cesium/internal/segment/read_test.go: Reader osFS Should read with no"
            " allocation"
        ]

    def test_should_name_each_vitest_test_once_with_its_package(self) -> None:
        assert keys(fixture("vitest")) == [
            "console/src/platform/icd/stored/useHolders.browser.spec.ts: useHolders >"
            " should read pages only until it finds each message",
            "console/src/platform/icd/stored/useHolders.browser.spec.ts: useHolders >"
            " should read no more ICDs once it has read every ICD",
        ]

    def test_should_name_every_test_of_a_run_that_lost_the_core(self) -> None:
        found = keys(fixture("vitest_many"))
        assert len(found) == 8
        assert found[0] == (
            "client/ts/src/ethercat/master/where.spec.ts: live list order > should"
            " order names by lower case"
        )

    def test_should_name_the_file_of_a_pytest_collection_error(self) -> None:
        assert keys(fixture("pytest")) == ["client/py/tests/test_synnax.py: (file)"]

    def test_should_name_a_failed_integration_test(self) -> None:
        assert keys(fixture("integration")) == [
            "integration task/ni_counter_read_forms"
        ]

    def test_should_call_a_full_windows_disk_infra(self) -> None:
        verdict = read(fixture("disk_full"))
        assert (verdict.kind, verdict.reason) == ("infra", "disk full")

    def test_should_call_a_missing_ubuntu_package_infra(self) -> None:
        verdict = read(fixture("apt_fetch"))
        assert (verdict.kind, verdict.reason) == ("infra", "package mirror")

    def test_should_call_a_timed_out_cache_save_infra(self) -> None:
        verdict = read(fixture("action_timeout"))
        assert (verdict.kind, verdict.reason) == ("infra", "timeout")

    def test_should_skip_a_checkout_timeout_that_a_retry_recovered(self) -> None:
        verdict = read(fixture("checkout_retried"), "The action has timed out.\n")
        assert (verdict.kind, verdict.reason) == ("unknown", "no test failed")
        assert verdict.error == "pull request 12345 has no head commit"

    def test_should_skip_a_checkout_error_that_a_retry_recovered(self) -> None:
        lines = fixture("checkout_retried").splitlines()
        failed = [
            "2026-12-19T01:00:01.0000000Z fatal: unable to access"
            " 'https://github.com/synnaxlabs/synnax/': Could not resolve host:"
            " github.com",
            "2026-12-19T01:00:01.1000000Z ##[error]The process '/usr/bin/git' failed"
            " with exit code 128",
        ]
        log = "\n".join([*lines[:6], *failed, *lines[7:]])
        notes = "The process '/usr/bin/git' failed with exit code 128\n"
        verdict = read(log, notes)
        assert (verdict.kind, verdict.reason) == ("unknown", "no test failed")
        assert verdict.error == "pull request 12345 has no head commit"

    def test_should_call_a_timeout_of_the_last_checkout_try_infra(self) -> None:
        lines = fixture("checkout_retried").splitlines()
        # The second try times out too, and no try follows it.
        log = "\n".join([*lines[:13], lines[6]])
        verdict = read(log, "The action has timed out.\nThe action has timed out.\n")
        assert (verdict.kind, verdict.reason) == ("infra", "timeout")
        assert verdict.error == "The action has timed out."

    def test_should_call_a_wait_for_a_group_that_left_the_queue_collateral(
        self,
    ) -> None:
        assert read(fixture("wait_for_turn")).kind == "collateral"

    def test_should_keep_the_last_lines_before_the_cleanup(self) -> None:
        tail = read(fixture("pytest")).tail
        assert tail.endswith("1382 deselected, 1 error in 4.31s ======================")
        assert "##[" not in tail
        assert "2026-12-09T" not in tail

    def test_should_end_the_tail_at_the_step_that_failed(self) -> None:
        tail = read(fixture("integration_steps")).tail
        assert tail.endswith("run-20261213T101359Z-tc_unix")
        assert "Uploaded bytes" not in tail
        assert "Failed: 2 (includes 2 failed, 0 killed, 0 timeout)" in tail

    def test_should_keep_the_first_error_of_each_test(self) -> None:
        errors = read(fixture("integration_steps")).errors
        assert list(errors) == [
            "integration schematic/multi_edit",
            "integration schematic/change_symbol",
        ]
        multi_edit = errors["integration schematic/multi_edit"]
        assert (
            "multi_edit > EXCEPTION: Locator expected to have attribute" in multi_edit
        )
        assert "in test_color_applies_to_selection" in multi_edit
        assert "Uploaded bytes" not in multi_edit
        change_symbol = errors["integration schematic/change_symbol"]
        assert "AssertionError: Expected one edge between the valves" in change_symbol

    def test_should_keep_no_error_for_a_test_the_log_does_not_name(self) -> None:
        assert read(fixture("ginkgo")).errors == {}

    def test_should_find_the_error_outside_a_name_that_holds_an_error_word(
        self,
    ) -> None:
        log = "\n".join(
            [
                "tests/test_a.py::test_raises_error started",
                *FILLER,
                "test_raises_error: AssertionError: boom",
                "FAILED tests/test_a.py::test_raises_error - AssertionError: boom",
            ]
        )
        error = read(log).errors["tests/test_a.py: test_raises_error"]
        assert error.startswith("filler")
        assert "test_raises_error: AssertionError: boom" in error

    def test_should_not_take_the_error_of_a_test_with_a_longer_name(self) -> None:
        log = "\n".join(
            [
                "test_read_timeout: AssertionError: late",
                *FILLER,
                "test_read: AssertionError: wrong value",
                "FAILED tests/test_a.py::test_read_timeout - AssertionError: late",
                "FAILED tests/test_a.py::test_read - AssertionError: wrong value",
            ]
        )
        errors = read(log).errors
        assert errors["tests/test_a.py: test_read"].split("\n")[10] == (
            "test_read: AssertionError: wrong value"
        )
        assert errors["tests/test_a.py: test_read_timeout"].startswith(
            "test_read_timeout: AssertionError: late"
        )

    def test_should_keep_no_error_for_tests_with_the_same_short_name(self) -> None:
        log = "\n".join(
            [
                "test_same: AssertionError: one",
                "test_same: AssertionError: two",
                "FAILED tests/a/test_x.py::test_same - AssertionError: one",
                "FAILED tests/b/test_x.py::test_same - AssertionError: two",
            ]
        )
        verdict = read(log)
        assert len(verdict.tests) == 2
        assert verdict.errors == {}

    def test_should_keep_the_tests_that_run_after_an_earlier_step_failed(
        self,
    ) -> None:
        log = "\n".join(
            [
                "##[group]Run check the hardware",
                "Device not found",
                "##[error]Process completed with exit code 1.",
                "##[group]Run the tests",
                "test_read: AssertionError: wrong value",
                "FAILED tests/test_a.py::test_read - AssertionError: wrong value",
                "##[error]Process completed with exit code 1.",
                "##[group]Run upload the results",
                "Uploaded bytes 1024",
                "Post job cleanup.",
            ]
        )
        verdict = read(log)
        assert verdict.tail.endswith(
            "FAILED tests/test_a.py::test_read - AssertionError: wrong value"
        )
        assert "Uploaded bytes" not in verdict.tail
        error = verdict.errors["tests/test_a.py: test_read"]
        assert "test_read: AssertionError: wrong value" in error


class TestCause:
    def test_should_name_the_error_line_of_an_integration_test(self) -> None:
        verdict = read(fixture("integration"))
        cause = verdict.causes["integration task/ni_counter_read_forms"]
        assert cause.startswith("ERROR: Locator.wait_for: InvalidSelectorError:")

    def test_should_name_the_error_line_of_each_vitest_test(self) -> None:
        causes = list(read(fixture("vitest")).causes.values())
        assert causes == [
            "TimeoutError: locator.hover: Timeout 14894ms exceeded.",
            'AssertionError: expected "more" to be called 1 times, but got 2 times',
        ]

    def test_should_join_the_lines_of_a_ginkgo_failure(self) -> None:
        [cause] = read(fixture("ginkgo")).causes.values()
        assert cause == "[FAILED] Expected <float64>: 1 to be zero-valued"

    def test_should_take_each_googletest_error_from_its_own_test(self) -> None:
        log = "\n".join(
            [
                "[ RUN      ] Suite.TestAlpha",
                "driver/x/x_test.cpp:10: Failure",
                "Expected equality of these values:",
                "[  FAILED  ] Suite.TestAlpha (1 ms)",
                "[ RUN      ] Suite.TestBeta",
                "driver/x/x_test.cpp:20: Failure",
                "Value of: ok",
                "Expected: true",
                "[  FAILED  ] Suite.TestBeta (1 ms)",
                "//driver/x:x_test                FAILED in 1.0s",
            ]
        )
        causes = read(log).causes
        assert causes["driver/x/x_test: Suite.TestAlpha"] == (
            "Expected equality of these values:"
        )
        assert causes["driver/x/x_test: Suite.TestBeta"] == "Expected: true"

    def test_should_not_take_the_error_of_the_next_conductor_test(self) -> None:
        log = "\n".join(
            [
                "15:07:08.15 | alpha_case > EXCEPTION",
                "15:07:08.15 | alpha_case > FAILED (❌)",
                "15:07:09.15 | beta_case > TimeoutError: waited 5 s",
                "15:07:09.15 | beta_case > FAILED (❌)",
                "=" * 60,
                "❌ group/alpha_case (1.0s)",
                "❌ group/beta_case (1.0s)",
                "=" * 60,
                "TEST EXECUTION SUMMARY",
                "=" * 60,
            ]
        )
        assert read(log).causes == {
            "integration group/beta_case": "TimeoutError: waited 5 s"
        }

    def test_should_name_the_first_error_that_github_logged(self) -> None:
        log = (
            "##[error]The action 'Test' has timed out after 25 minutes.\n"
            "##[error]Process completed with exit code 1.\n"
        )
        assert read(log).error == "The action 'Test' has timed out after 25 minutes."

    def test_should_name_the_last_output_line_of_the_failed_step(self) -> None:
        assert read(fixture("support_window")).error == (
            "The check uses TypeScript 5.8.3 5.9.3 6.0.3 7.0.2: change versions to"
            " 5.8.3 5.9.3 6.0.3 7.0.2 7.1.2"
        )

    def test_should_not_name_the_header_of_a_step_with_no_output(self) -> None:
        assert read(fixture("silent_step")).error == ""

    def test_should_name_no_error_when_no_step_failed(self) -> None:
        assert read("main.go:3:1: syntax error").error == ""

    def test_should_name_the_error_of_the_conductor_summary(self) -> None:
        """The summary's error line wins over an earlier error line of the case."""
        log = fixture("hitl").replace(
            "analog_read > FAILED (❌)",
            "analog_read > ValueError: a channel failed to open",
            1,
        )
        assert read(log).causes == {
            "integration ni/analog_read": (
                "ERROR: Value of ai_0 was 0.0, expected 5.0 ± 0.1"
            )
        }


class TestRetried:
    """The integration conductor runs a failed case again, and the summary marks a case
    that passed then."""

    def test_should_name_a_case_that_passed_on_retry(self) -> None:
        verdict = read(fixture("hitl"))
        assert [t.key() for t in verdict.tests] == ["integration ni/analog_read"]
        assert [t.key() for t in verdict.retried] == ["integration ni/digital_write"]

    def test_should_name_a_retried_case_when_no_case_failed(self) -> None:
        log = (
            f"{RULE}\n✅ modbus/coil_write (20.0s)\n⚠️ ni/digital_write (29.0s)\n"
            f"{RULE}\nTEST EXECUTION SUMMARY\n{RULE}\n"
            "##[error]Missing HITL hardware: cRIO. See the job summary.\n"
            "##[error]Process completed with exit code 1.\n"
        )
        verdict = read(log)
        assert (verdict.kind, verdict.error) == (
            "unknown",
            "Missing HITL hardware: cRIO. See the job summary.",
        )
        assert [t.key() for t in verdict.retried] == ["integration ni/digital_write"]

    def test_should_not_name_a_retried_line_outside_the_summary(self) -> None:
        assert read("⚠️ ni/digital_write is slow\n").retried == ()


class TestReadInfra:
    def test_should_find_a_lost_runner_in_the_annotations(self) -> None:
        verdict = read("", LOST)
        assert (verdict.kind, verdict.reason) == ("infra", "runner lost")
        assert verdict.tail == LOST

    def test_should_find_a_runner_shutdown(self) -> None:
        assert read(SHUTDOWN).reason == "runner lost"

    def test_should_call_out_of_memory_infra_even_when_tests_failed(self) -> None:
        verdict = read(f"{fixture('vitest')}\n{OOM}")
        assert (verdict.kind, verdict.reason) == ("infra", "out of memory")

    def test_should_find_a_denied_registry_pull(self) -> None:
        assert read(REGISTRY).reason == "registry"

    def test_should_find_a_registry_that_did_not_answer_a_push(self) -> None:
        verdict = read(REGISTRY_TIMEOUT)
        assert (verdict.kind, verdict.reason) == ("infra", "registry")

    def test_should_find_a_rate_limit(self) -> None:
        assert read(RATE_LIMIT).reason == "rate limit"

    def test_should_find_a_network_fault(self) -> None:
        assert read(NETWORK).reason == "network"

    def test_should_find_a_job_timeout_in_the_annotations(self) -> None:
        assert read("", JOB_TIMEOUT).reason == "timeout"

    def test_should_prefer_failed_tests_over_a_network_fault(self) -> None:
        assert read(f"{fixture('ginkgo')}\n{NETWORK}").kind == "tests"

    def test_should_call_a_build_error_unknown(self) -> None:
        verdict = read("main.go:3:1: syntax error\n##[error]Process completed with 1.")
        assert verdict.kind == "unknown"
        assert verdict.tail == "main.go:3:1: syntax error"


class TestReadTests:
    def test_should_name_a_vitest_test_of_a_browser_project(self) -> None:
        assert keys(VITEST_BROWSER) == [
            "client/ts/src/framer/streamer.spec.ts: Streamer > closes"
        ]

    def test_should_name_a_pytest_test_by_the_package_of_its_run(self) -> None:
        log = (
            "rootdir: /home/runner/work/synnax/synnax/x/py\n"
            "FAILED tests/test_a.py::test_a - assert False\n"
            "rootdir: /home/runner/work/synnax/synnax/freighter/py\n"
            "FAILED tests/test_http.py::test_b - assert False\n"
        )
        assert keys(log) == [
            "x/py/tests/test_a.py: test_a",
            "freighter/py/tests/test_http.py: test_b",
        ]

    def test_should_name_a_pytest_test_in_a_container_from_the_repository_root(
        self,
    ) -> None:
        log = "rootdir: /synnax/freighter/py\nFAILED tests/test_http.py::test_a\n"
        assert keys(log) == ["freighter/py/tests/test_http.py: test_a"]

    def test_should_name_pytest_ids_with_spaces(self) -> None:
        assert [t.name for t in read(PYTEST_IDS).tests] == [
            "TestTimeStamp::test_add[stamp + stamp]",
            "TestTimeStamp::test_sub[span - stamp]",
        ]

    def test_should_name_a_parametrized_googletest(self) -> None:
        assert keys(GTEST_PARAM) == [
            "driver/modbus/device/device_test: Units/DeviceTest.Reads/0"
        ]

    def test_should_name_a_bazel_target_that_timed_out(self) -> None:
        assert keys(BAZEL_TIMEOUT) == ["driver/task/manager_test: manager_test"]

    def test_should_name_a_crashed_target_next_to_googletest_names(self) -> None:
        assert keys(BAZEL_CRASH) == [
            "ModbusDevice.CountsRequestsOfEachUnit",
            "driver/modbus/device/device_test: device_test",
            "driver/rack/state_test: state_test",
        ]

    def test_should_name_conductor_timeouts_and_kills(self) -> None:
        assert keys(CONDUCTOR) == [
            "integration task/modbus_read",
            "integration arc/control",
        ]

    def test_should_not_name_an_error_line_of_an_integration_script(self) -> None:
        assert read("❌ Error: artifact download failed\n").kind == "unknown"

    def test_should_not_name_a_failed_copyright_check(self) -> None:
        assert read(COPYRIGHT).kind == "unknown"

    def test_should_call_a_full_disk_in_a_go_build_infra(self) -> None:
        verdict = read(GO_DISK)
        assert (verdict.kind, verdict.reason) == ("infra", "disk full")

    def test_should_keep_a_failed_spec_that_injects_enospc_a_test(self) -> None:
        assert read(FAULT_SPEC).kind == "tests"

    def test_should_name_go_tests_and_subtests(self) -> None:
        assert keys(GO_TEST) == ["TestHTTPStream", "TestHTTPStream/write_deadline"]

    def test_should_name_the_file_of_a_vitest_suite_that_failed_to_load(self) -> None:
        assert keys(VITEST_SUITE) == ["client/ts/src/framer/streamer.spec.ts: (file)"]

    def test_should_give_googletest_names_the_file_of_the_one_failed_target(
        self,
    ) -> None:
        assert keys(BAZEL_GTEST) == [
            "driver/modbus/device/device_test: ModbusDevice.CountsRequestsOfEachUnit"
        ]

    def test_should_name_a_bazel_target_without_googletest_output(self) -> None:
        assert keys(BAZEL) == ["driver/task/manager_test: manager_test"]


class TestFlaky:
    def test_should_match_a_bazel_target_to_its_test_file(self) -> None:
        test = read(BAZEL_GTEST).tests[0]
        entry = flaky(test, FLAKES)
        assert entry is not None
        assert entry["path"] == "driver/modbus/device/device_test.cpp"

    def test_should_match_a_file_named_from_its_package_root(self) -> None:
        test = FailedTest(file="src/feature/project/Toolbar.browser.spec.ts", name="x")
        assert flaky(test, FLAKES) is not None

    def test_should_not_match_a_file_with_another_name(self) -> None:
        test = FailedTest(file="cesium/internal/segment/read_test.go", name="x")
        assert flaky(test, FLAKES) is None

    def test_should_not_match_a_test_with_no_file(self) -> None:
        assert flaky(FailedTest(file="", name="TestHTTPStream"), FLAKES) is None


class TestFlakes:
    def test_should_give_each_file_the_date_of_its_last_fix(self) -> None:
        assert [
            f["path"]
            for f in FLAKES
            if not re.fullmatch(r"\d{4}-\d\d-\d\d", f.get("last_fixed", ""))
        ] == []

    def test_should_list_two_or_more_fixes_for_each_file(self) -> None:
        assert [f["path"] for f in FLAKES if len(f["fixes"]) < 2] == []
