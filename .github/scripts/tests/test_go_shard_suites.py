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

import go_shard_suites
from go_shard_suites import Time

SUITES = [".", "./a", "./a/x", "./b", "./c", "./d", "./e"]


def shard(
    tmp_path: Path,
    times: dict[str, list[float]],
    index: int,
    count: int,
    capsys: pytest.CaptureFixture[str],
    suites: list[str] = SUITES,
) -> list[str]:
    path = tmp_path / "times.json"
    path.write_text(json.dumps(times))
    code = go_shard_suites.main(
        ["--times", str(path), str(index), str(count)], lambda: list(suites)
    )
    assert code == 0
    return capsys.readouterr().out.split()


class TestSplit:
    def test_should_give_every_suite_to_one_shard_in_order(self) -> None:
        times = [Time(float(i + 1), 1.0) for i in range(7)]
        for count in (1, 2, 3, 4):
            runs = go_shard_suites.split(times, count, 2)
            assert len(runs) == count
            assert [i for r in runs for i in r] == list(range(7))

    def test_should_minimize_the_slowest_shard(self) -> None:
        times = [Time(0.0, s) for s in (5.0, 1.0, 1.0, 1.0, 1.0, 1.0)]
        assert go_shard_suites.split(times, 2, 2) == [range(0, 1), range(1, 6)]

    def test_should_count_the_first_build_alone(self) -> None:
        times = [Time(0.0, 3.0), Time(8.0, 0.0), Time(0.0, 3.0)]
        # A run that starts with the heavy build takes 8 + 3, and one that ends with
        # it takes 3 + 8 / 2.
        assert go_shard_suites.split(times, 2, 2) == [range(0, 2), range(2, 3)]

    def test_should_build_the_other_suites_jobs_at_a_time(self) -> None:
        times = [Time(4.0, 0.0)] * 4
        assert go_shard_suites.split(times, 1, 4) == [range(0, 4)]
        # With one job, a run of three takes 12 and a run of two takes 8.
        assert go_shard_suites.split(times, 2, 1) == [range(0, 2), range(2, 4)]

    def test_should_leave_shards_empty_when_suites_run_out(self) -> None:
        runs = go_shard_suites.split([Time(1.0, 1.0)], 3, 2)
        assert [len(r) for r in runs] == [1, 0, 0]


class TestFill:
    def test_should_give_an_unrecorded_suite_the_median_times(self) -> None:
        times = {"./a": Time(1.0, 10.0), "./b": Time(3.0, 20.0), "./c": Time(9.0, 0.0)}
        assert go_shard_suites.fill(["./a", "./new"], times) == [
            Time(1.0, 10.0),
            Time(3.0, 10.0),
        ]


class TestMain:
    def test_should_print_the_suites_of_one_shard(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        times = {s: [0.0, 1.0] for s in SUITES}
        times["./d"] = [0.0, 5.0]
        assert shard(tmp_path, times, 1, 2, capsys) == SUITES[:5]
        assert shard(tmp_path, times, 2, 2, capsys) == ["./d", "./e"]

    def test_should_split_a_module_without_recorded_times_by_count(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        shards = [shard(tmp_path, {}, i, 3, capsys) for i in (1, 2, 3)]
        assert max(len(s) for s in shards) == 3
        assert [s for part in shards for s in part] == SUITES

    def test_should_reject_a_shard_out_of_range(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        with pytest.raises(SystemExit) as raised:
            shard(tmp_path, {}, 5, 4, capsys)
        assert raised.value.code == 2

    def test_should_require_the_times_file(self) -> None:
        with pytest.raises(SystemExit) as raised:
            go_shard_suites.main(["1", "2"], lambda: list(SUITES))
        assert raised.value.code == 2
