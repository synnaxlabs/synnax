#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import stat
import subprocess
from pathlib import Path

import pytest

import compare_cpp_bench
from compare_cpp_bench import (
    Case,
    binaries,
    change,
    confirm,
    duration,
    identical,
    main,
    measure,
    regressed,
    regressions,
    run,
    slower,
    table,
    times,
)


def make_binary(directory: Path, name: str, script: str = "") -> Path:
    path = directory / name
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(f"#!/bin/sh\n{script}\n")
    path.chmod(path.stat().st_mode | stat.S_IXUSR)
    return path


class TestBinaries:
    """Tests for finding the benchmark binaries of a build."""

    def test_should_list_executables_by_relative_path(self, tmp_path: Path) -> None:
        make_binary(tmp_path, "driver/codec/codec_bench")
        (tmp_path / "notes.txt").write_text("")
        assert binaries(tmp_path) == {"driver/codec/codec_bench"}


class TestIdentical:
    """Tests for finding the binaries the change cannot affect."""

    def test_should_list_binaries_with_the_same_content(self, tmp_path: Path) -> None:
        base, head = tmp_path / "base", tmp_path / "head"
        make_binary(base, "same_bench", "exit 0")
        make_binary(head, "same_bench", "exit 0")
        make_binary(base, "changed_bench", "exit 0")
        make_binary(head, "changed_bench", "exit 1")
        make_binary(head, "new_bench")
        make_binary(base, "gone_bench")
        names = ["changed_bench", "gone_bench", "new_bench", "same_bench"]
        assert identical(base, head, names) == ["same_bench"]


class TestTimes:
    """Tests for reading a Google Benchmark JSON report."""

    def test_should_convert_each_case_to_nanoseconds(self) -> None:
        report = {
            "benchmarks": [
                {"name": "BM_A", "real_time": 2.0, "time_unit": "us"},
                {"name": "BM_B/8", "real_time": 3.0, "time_unit": "ns"},
                {"name": "BM_C", "real_time": 1.5, "time_unit": "ms"},
            ]
        }
        assert times(report) == {
            "BM_A": {"time": 2000.0},
            "BM_B/8": {"time": 3.0},
            "BM_C": {"time": 1.5e6},
        }

    def test_should_skip_aggregates(self) -> None:
        report = {
            "benchmarks": [
                {"name": "BM_A", "real_time": 1.0, "time_unit": "ns"},
                {
                    "name": "BM_A_mean",
                    "run_type": "aggregate",
                    "real_time": 9.0,
                    "time_unit": "ns",
                },
            ]
        }
        assert times(report) == {"BM_A": {"time": 1.0}}

    def test_should_take_the_median_of_the_repetitions(self) -> None:
        report = {
            "benchmarks": [
                {"name": "BM_A", "real_time": t, "time_unit": "ns"} for t in (5, 1, 2)
            ]
        }
        assert times(report) == {"BM_A": {"time": 2.0}}

    def test_should_take_the_median_of_each_latency_counter(self) -> None:
        report = {
            "benchmarks": [
                {
                    "name": "BM_A",
                    "real_time": t,
                    "time_unit": "ns",
                    "p50_ns": t,
                    "p99_ns": 10 * t,
                    "p100_ns": 100 * t,
                }
                for t in (5, 1, 2)
            ]
        }
        assert times(report) == {
            "BM_A": {"time": 2.0, "p50": 2.0, "p99": 20.0, "p100": 200.0}
        }

    def test_should_take_the_median_of_the_repetitions_with_counters(self) -> None:
        report = {
            "benchmarks": [
                {"name": "BM_A", "real_time": 1, "time_unit": "ns", "p100_ns": 50},
                {"name": "BM_A", "real_time": 2, "time_unit": "ns"},
                {"name": "BM_A", "real_time": 3, "time_unit": "ns", "p100_ns": 70},
            ]
        }
        assert times(report) == {"BM_A": {"time": 2.0, "p100": 60.0}}

    def test_should_raise_on_a_case_error(self) -> None:
        report = {
            "benchmarks": [
                {
                    "name": "BM_A",
                    "error_occurred": True,
                    "error_message": "no Core",
                    "real_time": 0.0,
                    "time_unit": "ns",
                }
            ]
        }
        with pytest.raises(ValueError, match="BM_A: no Core"):
            times(report)


class TestRun:
    """Tests for running one binary."""

    def test_should_read_the_report_the_binary_writes(self, tmp_path: Path) -> None:
        report = json.dumps(
            {"benchmarks": [{"name": "BM_A", "real_time": 4, "time_unit": "ns"}]}
        )
        script = f"""for arg; do case $arg in
            --benchmark_out=*) printf '%s' '{report}' > "${{arg#*=}}";;
        esac; done"""
        assert run(make_binary(tmp_path, "a_bench", script), "0.1s", 3) == {
            "BM_A": {"time": 4}
        }

    def test_should_run_a_new_copy_each_time(self, tmp_path: Path) -> None:
        log = tmp_path / "runs.txt"
        report = json.dumps({"benchmarks": []})
        script = f"""echo "$0" >> {log}
        for arg; do case $arg in
            --benchmark_out=*) printf '%s' '{report}' > "${{arg#*=}}";;
        esac; done"""
        binary = make_binary(tmp_path / "build", "a_bench", script)
        run(binary, "0.1s", 3)
        run(binary, "0.1s", 3)
        first, second = (Path(p) for p in log.read_text().splitlines())
        assert first != second
        assert binary not in (first, second)
        assert first.name == second.name == "a_bench"

    def test_should_repeat_the_cases_in_a_random_order(self, tmp_path: Path) -> None:
        log = tmp_path / "args.txt"
        report = json.dumps({"benchmarks": []})
        script = f"""echo "$@" >> {log}
        for arg; do case $arg in
            --benchmark_out=*) printf '%s' '{report}' > "${{arg#*=}}";;
        esac; done"""
        run(make_binary(tmp_path / "build", "a_bench", script), "0.1s", 4)
        args = log.read_text().split()
        assert "--benchmark_repetitions=4" in args
        assert "--benchmark_enable_random_interleaving=true" in args

    def test_should_raise_when_the_binary_fails(self, tmp_path: Path) -> None:
        with pytest.raises(subprocess.CalledProcessError):
            run(make_binary(tmp_path, "a_bench", "exit 3"), "0.1s", 3)


class TestMeasure:
    """Tests for running both builds."""

    def test_should_alternate_the_build_that_runs_first(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        base, head = tmp_path / "base", tmp_path / "head"
        make_binary(base, "x_bench")
        make_binary(head, "x_bench")
        make_binary(head, "new_bench")
        order: list[str] = []

        def fake_run(
            binary: Path, min_time: str, repetitions: int
        ) -> dict[str, dict[str, float]]:
            order.append(f"{binary.parent.name}/{binary.name}")
            return {"BM_A": {"time": 1.0 if binary.parent == base else 2.0}}

        monkeypatch.setattr(compare_cpp_bench, "run", fake_run)
        cases, failures = measure(base, head, ["new_bench", "x_bench"], 2, "0.1s", 3)
        assert failures == {}
        assert order == [
            "head/new_bench",
            "base/x_bench",
            "head/x_bench",
            "head/new_bench",
            "head/x_bench",
            "base/x_bench",
        ]
        assert cases[("x_bench", "BM_A")] == Case([1.0, 1.0], [2.0, 2.0])
        assert cases[("new_bench", "BM_A")] == Case([], [2.0, 2.0])

    def test_should_continue_the_alternation_from_the_first_round(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        base, head = tmp_path / "base", tmp_path / "head"
        make_binary(base, "x_bench")
        make_binary(head, "x_bench")
        order: list[str] = []

        def fake_run(
            binary: Path, min_time: str, repetitions: int
        ) -> dict[str, dict[str, float]]:
            order.append(binary.parent.name)
            return {"BM_A": {"time": 1.0}}

        monkeypatch.setattr(compare_cpp_bench, "run", fake_run)
        cases, _ = measure(base, head, ["x_bench"], 4, "0.1s", 3, 1)
        assert order == ["head", "base", "base", "head", "head", "base"]
        assert cases[("x_bench", "BM_A")] == Case([1.0] * 3, [1.0] * 3)
        out = capsys.readouterr().out
        assert "Round 2/4: head x_bench" in out
        assert "Round 1/4" not in out

    def test_should_stop_running_a_failed_binary(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        base, head = tmp_path / "base", tmp_path / "head"
        make_binary(base, "x_bench")
        make_binary(head, "x_bench")
        order: list[str] = []

        def fake_run(
            binary: Path, min_time: str, repetitions: int
        ) -> dict[str, dict[str, float]]:
            order.append(binary.parent.name)
            if binary.parent == base:
                raise ValueError("BM_A: no device")
            return {"BM_A": {"time": 2.0}}

        monkeypatch.setattr(compare_cpp_bench, "run", fake_run)
        cases, failures = measure(base, head, ["x_bench"], 3, "0.1s", 3)
        assert order == ["base", "head", "head", "head"]
        assert failures == {("base", "x_bench"): "BM_A: no device"}
        assert cases[("x_bench", "BM_A")] == Case([], [2.0, 2.0, 2.0])

    def test_should_run_the_layout_of_each_round(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        base, head = tmp_path / "base", tmp_path / "head"
        for layout in ("0", "1"):
            make_binary(base / layout, "x_bench")
            make_binary(head / layout, "x_bench")
        order: list[str] = []

        def fake_run(
            binary: Path, min_time: str, repetitions: int
        ) -> dict[str, dict[str, float]]:
            order.append(binary.relative_to(tmp_path).parent.as_posix())
            return {"BM_A": {"time": 1.0}}

        monkeypatch.setattr(compare_cpp_bench, "run", fake_run)
        measure(base, head, ["x_bench"], 4, "0.1s", 3, 1, 2)
        assert order == ["head/1", "base/1", "base/0", "head/0", "head/1", "base/1"]


class TestRegressed:
    """Tests for judging one case against the budget."""

    def test_should_flag_a_slowdown_past_the_budget(self) -> None:
        assert slower(Case([100, 101, 99], [120, 121, 119]), 10)

    def test_should_pass_a_slowdown_within_the_budget(self) -> None:
        assert not slower(Case([100, 101, 99], [105, 106, 104]), 10)

    def test_should_pass_when_the_times_overlap(self) -> None:
        assert not slower(Case([100, 101, 140], [120, 121, 119]), 10)

    def test_should_pass_a_speedup(self) -> None:
        assert not slower(Case([100, 101, 99], [50, 51, 49]), 10)

    def test_should_pass_a_case_one_build_lacks(self) -> None:
        assert not slower(Case([], [100]), 10)
        assert not slower(Case([100], []), 10)

    def test_should_compute_the_change_of_the_medians(self) -> None:
        assert change(Case([100, 200, 300], [150, 300, 450])) == 50

    def test_should_flag_a_tail_past_the_tail_budget(self) -> None:
        case = Case(
            [100, 100],
            [100, 100],
            {"p50": Case([90, 90], [90, 90]), "p100": Case([1000, 1000], [1300, 1300])},
        )
        assert regressed(case, 10, 25) == ["p100"]

    def test_should_pass_a_tail_within_the_tail_budget(self) -> None:
        case = Case([100], [100], {"p99": Case([1000, 1000], [1200, 1200])})
        assert regressed(case, 10, 25) == []

    def test_should_judge_p50_against_the_budget(self) -> None:
        case = Case([100], [100], {"p50": Case([100, 100], [115, 115])})
        assert regressed(case, 10, 25) == ["p50"]

    def test_should_list_the_time_first(self) -> None:
        case = Case(
            [100, 100],
            [200, 200],
            {"p100": Case([100, 100], [200, 200]), "p50": Case([100, 100], [200, 200])},
        )
        assert regressed(case, 10, 25) == ["time", "p50", "p100"]


class TestRegressions:
    """Tests for listing the regressed cases."""

    def test_should_skip_the_cases_of_a_failed_binary(self) -> None:
        slow = Case([100, 100], [200, 200])
        cases = {("a_bench", "BM_A"): slow, ("b_bench", "BM_B"): slow}
        failures = {("base", "b_bench"): "boom"}
        assert regressions(cases, failures, 10, 25) == [("a_bench", "BM_A")]


class TestConfirm:
    """Tests for running the binaries of regressed cases again."""

    def fake_measure(
        self, monkeypatch: pytest.MonkeyPatch, more: dict[tuple[str, str], Case]
    ) -> list[list[str]]:
        calls: list[list[str]] = []

        def fake(
            base: Path,
            head: Path,
            names: list[str],
            rounds: int,
            min_time: str,
            repetitions: int,
            first: int = 0,
            layouts: int = 1,
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            calls.append(names)
            self.rounds.append((first, rounds, layouts))
            return more, dict(failures)

        failures: dict[tuple[str, str], str] = {}
        self.failures = failures
        self.rounds: list[tuple[int, int, int]] = []
        monkeypatch.setattr(compare_cpp_bench, "measure", fake)
        return calls

    def test_should_run_only_the_binaries_of_regressed_cases(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        calls = self.fake_measure(monkeypatch, {})
        cases = {
            ("a_bench", "BM_A"): Case([100, 100], [200, 200]),
            ("a_bench", "BM_B"): Case([100, 100], [100, 100]),
            ("b_bench", "BM_C"): Case([100, 100], [100, 100]),
        }
        confirm(Path("base"), Path("head"), cases, {}, 2, "0.1s", 3, 10, 25)
        assert calls == [["a_bench"]]

    def test_should_run_the_new_rounds_on_their_own_layouts(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        self.fake_measure(monkeypatch, {})
        cases = {("a_bench", "BM_A"): Case([100, 100], [200, 200])}
        confirm(Path("base"), Path("head"), cases, {}, 5, "0.1s", 3, 10, 25, 10)
        assert self.rounds == [(5, 10, 10)]

    def test_should_not_run_when_nothing_regressed(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        calls = self.fake_measure(monkeypatch, {})
        cases = {("a_bench", "BM_A"): Case([100, 100], [100, 100])}
        confirm(Path("base"), Path("head"), cases, {}, 2, "0.1s", 3, 10, 25)
        assert calls == []

    def test_should_pass_a_case_the_new_rounds_overlap(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        self.fake_measure(monkeypatch, {("a_bench", "BM_A"): Case([210], [100])})
        cases = {("a_bench", "BM_A"): Case([100, 100], [200, 200])}
        confirm(Path("base"), Path("head"), cases, {}, 1, "0.1s", 3, 10, 25)
        assert cases[("a_bench", "BM_A")] == Case([100, 100, 210], [200, 200, 100])
        assert regressions(cases, {}, 10, 25) == []

    def test_should_keep_a_case_that_regresses_again(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        self.fake_measure(monkeypatch, {("a_bench", "BM_A"): Case([100], [200])})
        cases = {("a_bench", "BM_A"): Case([100, 100], [200, 200])}
        confirm(Path("base"), Path("head"), cases, {}, 1, "0.1s", 3, 10, 25)
        assert regressions(cases, {}, 10, 25) == [("a_bench", "BM_A")]

    def test_should_merge_the_tails_of_the_new_rounds(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        more = Case([100], [100], {"p99": Case([10], [10]), "p100": Case([20], [20])})
        self.fake_measure(monkeypatch, {("a_bench", "BM_A"): more})
        tails = {"p99": Case([10, 10], [20, 20])}
        cases = {("a_bench", "BM_A"): Case([100, 100], [100, 100], tails)}
        confirm(Path("base"), Path("head"), cases, {}, 1, "0.1s", 3, 10, 25)
        assert cases[("a_bench", "BM_A")].tails == {
            "p99": Case([10, 10, 10], [20, 20, 10]),
            "p100": Case([20], [20]),
        }
        assert regressions(cases, {}, 10, 25) == []

    def test_should_keep_the_first_verdict_when_base_fails(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self.fake_measure(monkeypatch, {("a_bench", "BM_A"): Case([], [100])})
        self.failures[("base", "a_bench")] = "boom"
        cases = {("a_bench", "BM_A"): Case([100, 100], [200, 200])}
        failures: dict[tuple[str, str], str] = {}
        confirm(Path("base"), Path("head"), cases, failures, 1, "0.1s", 3, 10, 25)
        assert failures == {}
        assert cases[("a_bench", "BM_A")] == Case([100, 100], [200, 200])
        assert regressions(cases, failures, 10, 25) == [("a_bench", "BM_A")]
        assert "::warning::base a_bench failed to confirm: boom" in (
            capsys.readouterr().out
        )

    def test_should_record_a_head_failure(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        self.fake_measure(monkeypatch, {})
        self.failures[("head", "a_bench")] = "boom"
        cases = {("a_bench", "BM_A"): Case([100, 100], [200, 200])}
        failures: dict[tuple[str, str], str] = {}
        confirm(Path("base"), Path("head"), cases, failures, 1, "0.1s", 3, 10, 25)
        assert failures == {("head", "a_bench"): "boom"}


class TestDuration:
    """Tests for formatting a time."""

    @pytest.mark.parametrize(
        ("ns", "text"),
        [
            (12.34, "12.3 ns"),
            (999.4, "999 ns"),
            (999.7, "1 µs"),
            (1500, "1.5 µs"),
            (2.5e6, "2.5 ms"),
            (3e9, "3 s"),
        ],
    )
    def test_should_pick_the_largest_unit(self, ns: float, text: str) -> None:
        assert duration(ns) == text


class TestTable:
    """Tests for the Markdown report."""

    def test_should_list_regressions_first(self) -> None:
        report = table(
            {
                ("a_bench", "BM_Fast"): Case([100, 100], [100, 100]),
                ("b_bench", "BM_Slow"): Case([100, 100], [200, 200]),
                ("c_bench", "BM_New"): Case([], [10]),
                ("d_bench", "BM_Gone"): Case([10], []),
            },
            {},
            ["e_bench"],
            10,
            25,
        )
        rows = report.splitlines()[4:]
        assert rows == [
            "| `b_bench` | `BM_Slow` | 100 ns | 200 ns | +100.0% | - | - | - "
            "| regressed: time |",
            "| `a_bench` | `BM_Fast` | 100 ns | 100 ns | +0.0% | - | - | - | ok |",
            "| `c_bench` | `BM_New` | - | 10 ns | - | - | - | - | new |",
            "| `d_bench` | `BM_Gone` | 10 ns | - | - | - | - | - | removed |",
            "| `e_bench` | - | - | - | - | - | - | - | unchanged |",
        ]
        assert report.startswith("Budget: 10% on the time and P50, 25% on P99")

    def test_should_show_the_tails_of_a_latency_case(self) -> None:
        tails = {
            "p50": Case([1000, 1000], [1000, 1000]),
            "p99": Case([2000, 2000], [2100, 2100]),
            "p100": Case([10000, 10000], [20000, 20000]),
        }
        report = table(
            {
                ("a_bench", "BM_A"): Case([900, 900], [900, 900], tails),
                ("b_bench", "BM_New"): Case([], [10], {"p100": Case([], [50])}),
            },
            {},
            [],
            10,
            25,
        )
        rows = report.splitlines()[4:]
        assert rows == [
            "| `a_bench` | `BM_A` | 900 ns | 900 ns | +0.0% | 1 µs (+0.0%) "
            "| 2.1 µs (+5.0%) | 20 µs (+100.0%) | regressed: p100 |",
            "| `b_bench` | `BM_New` | - | 10 ns | - | - | - | 50 ns | new |",
        ]

    def test_should_mark_a_regressed_p99(self) -> None:
        tails = {"p99": Case([1000, 1000], [1500, 1500])}
        report = table(
            {("a_bench", "BM_A"): Case([900, 900], [900, 900], tails)},
            {},
            [],
            10,
            25,
        )
        assert report.splitlines()[4] == (
            "| `a_bench` | `BM_A` | 900 ns | 900 ns | +0.0% | - | 1.5 µs (+50.0%) "
            "| - | regressed: p99 |"
        )

    def test_should_mark_the_cases_of_a_failed_binary(self) -> None:
        report = table(
            {("a_bench", "BM_A"): Case([100], [300])},
            {("head", "a_bench"): "exit 1"},
            [],
            10,
            25,
        )
        lines = report.splitlines()
        assert lines[4] == (
            "| `a_bench` | `BM_A` | 100 ns | 300 ns | +200.0% | - | - | - | failed |"
        )
        assert lines[-1] == "head `a_bench` failed: exit 1"


class TestMain:
    """Tests for the command line."""

    def fake_measure(
        self,
        monkeypatch: pytest.MonkeyPatch,
        head: list[float],
        failures: dict[tuple[str, str], str] | None = None,
    ) -> None:
        def fake(
            *_: object,
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            return {("a_bench", "BM_A"): Case([100, 100, 100], list(head))}, dict(
                failures or {}
            )

        monkeypatch.setattr(compare_cpp_bench, "measure", fake)

    def test_should_fail_on_a_regression(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        summary = tmp_path / "summary.md"
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary))
        self.fake_measure(monkeypatch, [150, 150, 150])
        assert main(["base", "head"]) == 1
        assert "| regressed: time |" in summary.read_text()
        assert "::error::a_bench BM_A regressed (time) past the 10% budget" in (
            capsys.readouterr().out
        )

    def test_should_pass_a_regression_the_confirmation_clears(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        results = iter(
            [
                {("a_bench", "BM_A"): Case([100, 100, 100], [150, 150, 150])},
                {("a_bench", "BM_A"): Case([100, 100, 100], [100, 100, 100])},
            ]
        )

        def fake(
            *_: object,
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            return next(results), {}

        monkeypatch.setattr(compare_cpp_bench, "measure", fake)
        assert main(["base", "head"]) == 0

    def test_should_warn_on_a_regression_when_advisory(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        self.fake_measure(monkeypatch, [150, 150, 150])
        assert main(["base", "head", "--advisory"]) == 0
        assert "::warning::a_bench BM_A regressed" in capsys.readouterr().out

    def test_should_read_the_budget(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        self.fake_measure(monkeypatch, [150, 150, 150])
        assert main(["base", "head", "--budget", "60"]) == 0

    def test_should_pass_within_the_budget(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        self.fake_measure(monkeypatch, [105, 105, 105])
        assert main(["base", "head"]) == 0

    def test_should_warn_on_a_base_failure(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        self.fake_measure(monkeypatch, [150, 150, 150], {("base", "a_bench"): "boom"})
        assert main(["base", "head"]) == 0
        assert "::warning::base a_bench: boom" in capsys.readouterr().out

    def test_should_skip_an_unchanged_binary(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        summary = tmp_path / "summary.md"
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary))
        base, head = tmp_path / "base", tmp_path / "head"
        make_binary(base, "same_bench", "exit 0")
        make_binary(head, "same_bench", "exit 0")
        make_binary(base, "changed_bench", "exit 0")
        make_binary(head, "changed_bench", "exit 1")
        measured: list[list[str]] = []

        def fake(
            base: Path, head: Path, names: list[str], *_: object
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            measured.append(names)
            return {}, {}

        monkeypatch.setattr(compare_cpp_bench, "measure", fake)
        assert main([str(base), str(head)]) == 0
        assert measured == [["changed_bench"]]
        assert "Skipping same_bench: the base and head binaries are identical" in (
            capsys.readouterr().out
        )
        assert "| `same_bench` | - | - | - | - | - | - | - | unchanged |" in (
            summary.read_text()
        )

    def test_should_fail_on_a_head_failure(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        self.fake_measure(monkeypatch, [100, 100, 100], {("head", "a_bench"): "boom"})
        assert main(["base", "head", "--advisory"]) == 1
        assert "::error::head a_bench: boom" in capsys.readouterr().out

    def test_should_run_an_unchanged_binary_when_identical(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        base, head = tmp_path / "base", tmp_path / "head"
        make_binary(base, "same_bench", "exit 0")
        make_binary(head, "same_bench", "exit 0")
        measured: list[list[str]] = []

        def fake(
            base: Path, head: Path, names: list[str], *_: object
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            measured.append(names)
            return {}, {}

        monkeypatch.setattr(compare_cpp_bench, "measure", fake)
        assert main([str(base), str(head), "--identical"]) == 0
        assert measured == [["same_bench"]]

    def test_should_compare_the_first_layout_to_skip_an_unchanged_binary(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        base, head = tmp_path / "base", tmp_path / "head"
        for layout in ("0", "1"):
            make_binary(base / layout, "same_bench", "exit 0")
            make_binary(head / layout, "same_bench", "exit 0")
            make_binary(base / layout, "changed_bench", "exit 0")
            make_binary(head / layout, "changed_bench", "exit 1")
        measured: list[tuple[list[str], object]] = []

        def fake(
            base: Path, head: Path, names: list[str], *rest: object
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            measured.append((names, rest[-1]))
            return {}, {}

        monkeypatch.setattr(compare_cpp_bench, "measure", fake)
        assert main([str(base), str(head), "--layouts", "2"]) == 0
        assert measured == [(["changed_bench"], 2)]

    def test_should_read_the_tail_budget(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
        tails = {"p100": Case([100, 100, 100], [140, 140, 140])}

        def fake(
            *_: object,
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            case = Case([100, 100, 100], [100, 100, 100], dict(tails))
            return {("a_bench", "BM_A"): case}, {}

        monkeypatch.setattr(compare_cpp_bench, "measure", fake)
        assert main(["base", "head", "--tail-budget", "50"]) == 0
        assert main(["base", "head"]) == 1
        assert "BM_A regressed (p100)" in capsys.readouterr().out

    def test_should_fail_on_a_regressed_p99(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)

        def fake(
            *_: object,
        ) -> tuple[dict[tuple[str, str], Case], dict[tuple[str, str], str]]:
            tails = {"p99": Case([100, 100, 100], [200, 200, 200])}
            case = Case([100, 100, 100], [100, 100, 100], tails)
            return {("a_bench", "BM_A"): case}, {}

        monkeypatch.setattr(compare_cpp_bench, "measure", fake)
        assert main(["base", "head"]) == 1
        assert "::error::a_bench BM_A regressed (p99)" in capsys.readouterr().out
