#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from pathlib import Path

import pytest

import synnax as sy
from framework.target_filter import TargetFilter, split_csv
from tests.hitl import station

_TESTS = Path(__file__).parents[2] / "tests"


def _cases(suite: str) -> set[str]:
    config = json.loads((_TESTS / f"{suite}_tests.json").read_text())
    return {t["case"] for s in config["sequences"] for t in s["tests"]}


def _hardware(
    name: str, cases: tuple[str, ...], *, present: bool = True
) -> station.Hardware:
    def find(timeout: sy.TimeSpan) -> None:
        if not present:
            raise TimeoutError(f"{name} is not present within {timeout}")

    return station.Hardware(name=name, kind="Device", cases=cases, find=find)


class TestHardware:
    def test_every_case_is_a_hitl_case(self) -> None:
        known = _cases("hitl") | _cases("hitl_perf")
        # The list only builds closures, so it needs no Core.
        client = object.__new__(sy.Synnax)
        for hw in station.hardware(client):
            assert set(hw.cases) <= known, hw.name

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
        assert output.read_text() == ("exclude=hitl/a,hitl/shared,hitl/b\nmissing=2\n")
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
        assert output.read_text() == "exclude=\nmissing=0\n"
        assert not summary.exists()

    def test_exclude_skips_only_the_cases_of_the_missing_hardware(self) -> None:
        client = object.__new__(sy.Synnax)
        labjack = next(hw for hw in station.hardware(client) if hw.kind == "LabJack T4")
        selected = TargetFilter(
            exclude=split_csv(",".join(station.excluded_cases([labjack])))
        )
        assert selected.excluded("hitl/labjack_perf")
        assert not selected.excluded("hitl/server2_labjack")
        assert not selected.excluded("hitl/ni_cdaq")
