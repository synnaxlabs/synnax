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

import pytest

import synnax as sy
from framework.target_filter import TargetFilter, split_csv
from tests.hitl import ethercat, station

_TESTS = Path(__file__).parents[2] / "tests"


def _cases(suite: str) -> set[str]:
    config = json.loads((_TESTS / f"{suite}_tests.json").read_text())
    return {t["case"] for s in config["sequences"] for t in s["tests"]}


def _classes() -> set[str]:
    return {
        m
        for f in (_TESTS / "hitl").glob("*.py")
        for m in re.findall(r"^class (\w+)", f.read_text(), re.MULTILINE)
    }


def _client() -> sy.Synnax:
    # The list only builds closures, so it needs no Core.
    return object.__new__(sy.Synnax)


def _hardware(
    name: str, cases: tuple[str, ...], *, present: bool = True
) -> station.Hardware:
    def find(timeout: sy.TimeSpan) -> None:
        if not present:
            raise TimeoutError(f"{name} is not present within {timeout}")

    return station.Hardware(name=name, kind="Device", cases=cases, find=find)


class TestHardware:
    def test_every_case_is_a_hitl_case_or_class(self) -> None:
        known = _cases("hitl") | _cases("hitl_perf") | _classes()
        for hw in station.hardware(_client()):
            assert set(hw.cases) <= known, hw.name

    def test_leaves_out_the_ethercat_bus_when_its_fault_is_set(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(ethercat, "FAULT", "The bus is miswired")
        kinds = [hw.kind for hw in station.hardware(_client())]
        assert "EtherCAT bus" not in kinds
        assert "NI USB-6000" in kinds

    def test_server2_skips_only_its_classes_of_shared_cases(self) -> None:
        server2 = next(
            hw for hw in station.hardware(_client()) if hw.kind == "synnax-server-2"
        )
        selected = TargetFilter(exclude=split_csv(",".join(server2.cases)))
        for name in ["Server2ArcTimerLoaded", "CXArcLoopMove", "CXArcLoopOnServer2"]:
            assert selected.excluded(name)
        for name in ["WindowsArcTimer", "CXArcLoop", "CXArcLoopOnCore"]:
            assert not selected.excluded(name)
        assert not selected.excluded("hitl/arc_timing")

    def test_missing_line_names_the_hardware_and_the_cases(self) -> None:
        hw = _hardware("SY2Mod1", ("hitl/ni_cdaq", "hitl/ni_cdaq_perf"))
        assert hw.missing_line() == (
            "Missing Device at SY2Mod1. Skipped: hitl/ni_cdaq, hitl/ni_cdaq_perf"
        )


class TestFindMissing:
    def test_returns_only_the_missing_hardware(self) -> None:
        present = _hardware("a", ("hitl/a",))
        absent = _hardware("b", ("hitl/b",), present=False)
        assert station.find_missing([present, absent], timeout=0) == [absent]

    def test_waits_a_minimum_for_each_hardware_after_the_timeout(self) -> None:
        waits: list[sy.TimeSpan] = []
        hw = station.Hardware(name="a", kind="Device", cases=(), find=waits.append)
        station.find_missing([hw, hw], timeout=0)
        assert len(waits) == 2
        assert all(w >= 10 * sy.TimeSpan.SECOND for w in waits)

    def test_marks_only_the_hardware_whose_check_errs(self) -> None:
        def find(_: sy.TimeSpan) -> None:
            raise sy.NotFoundError("no embedded rack")

        broken = station.Hardware(name="a", kind="Device", cases=(), find=find)
        present = _hardware("b", ("hitl/b",))
        assert station.find_missing([broken, present], timeout=0) == [broken]


class TestReport:
    def test_writes_the_outputs_and_the_summary(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "output"
        summary = tmp_path / "summary"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary))
        missing = [
            _hardware("a", ("hitl/a", "hitl/shared")),
            _hardware("b", ("hitl/b", "hitl/shared")),
        ]
        station.report(missing)
        assert output.read_text() == (
            "exclude=hitl/a,hitl/shared,hitl/b\nmissing=2\nhitl=true\nhitl_perf=true\n"
        )
        assert "- Missing Device at a. Skipped: hitl/a, hitl/shared\n" in (
            summary.read_text()
        )

    def test_writes_no_summary_when_nothing_is_missing(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        output = tmp_path / "output"
        summary = tmp_path / "summary"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary))
        station.report([])
        assert output.read_text() == (
            "exclude=\nmissing=0\nhitl=true\nhitl_perf=true\n"
        )
        assert not summary.exists()

    def test_exclude_skips_only_the_cases_of_the_missing_hardware(self) -> None:
        labjack = next(
            hw for hw in station.hardware(_client()) if hw.kind == "LabJack T4"
        )
        selected = TargetFilter(
            exclude=split_csv(",".join(station.excluded_cases([labjack])))
        )
        assert selected.excluded("hitl/labjack_perf")
        assert not selected.excluded("hitl/server2_labjack")
        assert not selected.excluded("hitl/ni_cdaq")


class TestRuns:
    def test_runs_a_suite_with_a_case_left(self) -> None:
        assert station.runs("hitl", ["hitl/ni_cdaq"])

    def test_does_not_run_a_suite_with_every_case_excluded(self) -> None:
        assert not station.runs("hitl_perf", sorted(_cases("hitl_perf")))
