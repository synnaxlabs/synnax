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
from typing import ClassVar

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
        assert go_shard_suites.split(times, 2, 2) == [range(1), range(1, 6)]

    def test_should_count_the_first_build_alone(self) -> None:
        times = [Time(0.0, 3.0), Time(8.0, 0.0), Time(0.0, 3.0)]
        # A run that starts with the heavy build takes 8 + 3, and one that ends with
        # it takes 3 + 8 / 2.
        assert go_shard_suites.split(times, 2, 2) == [range(2), range(2, 3)]

    def test_should_build_the_other_suites_jobs_at_a_time(self) -> None:
        times = [Time(4.0, 0.0)] * 4
        assert go_shard_suites.split(times, 1, 4) == [range(4)]
        # With one job, a run of three takes 12 and a run of two takes 8.
        assert go_shard_suites.split(times, 2, 1) == [range(2), range(2, 4)]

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


def files_of(table: dict[str, list[str]]) -> go_shard_suites.FileLister:
    return lambda suite: list(table.get(suite, []))


class TestPlan:
    FILES: ClassVar[dict[str, list[str]]] = {
        ".": ["a_test.go", "b_test.go", "c_test.go", "d_test.go"]
    }

    def plan(
        self, run: float, recorded: dict[str, dict[str, float]], shards: int = 2
    ) -> list[go_shard_suites.Shard]:
        suites = [".", "./x", "./y"]
        times = [Time(1.0, run), Time(1.0, 1.0), Time(1.0, 1.0)]
        return go_shard_suites.plan(
            suites, times, recorded, shards, 2, "mod", files_of(self.FILES)
        )

    def test_should_keep_a_suite_whole_when_it_fits_in_one_shard(self) -> None:
        shards = self.plan(1.0, {})
        assert [s.parts for s in shards] == [[], []]
        assert [x for s in shards for x in s.suites] == [".", "./x", "./y"]

    def test_should_cut_a_long_suite_into_parts_by_file(self) -> None:
        recorded = {".": {"a_test.go": 40.0, "b_test.go": 30.0, "c_test.go": 20.0}}
        shards = self.plan(100.0, recorded)
        parts = [p for s in shards for p in s.parts]
        focus = [p for p in parts if "--focus-file=" in p]
        assert len(focus) == 2
        assert all(p.startswith(". ") for p in parts)
        # a and b are the two slowest files, so they go to different shards.
        assert sum("a_test" in p and "b_test" in p for p in focus) == 0

    def test_should_put_every_file_in_exactly_one_part(self) -> None:
        shards = self.plan(100.0, {}, shards=3)
        focus = [p for s in shards for p in s.parts if "--focus-file=" in p]
        for name in self.FILES["."]:
            assert sum(name.replace(".", "\\.") in p for p in focus) == 1

    def test_should_add_one_part_that_skips_every_file(self) -> None:
        shards = self.plan(100.0, {})
        skip = [p for s in shards for p in s.parts if "--skip-file=" in p]
        assert len(skip) == 1
        for name in self.FILES["."]:
            assert name.replace(".", "\\.") in skip[0]

    def test_should_count_the_specs_in_no_file_toward_the_skip_part(self) -> None:
        recorded = {".": {"a_test.go": 1.0, "b_test.go": 1.0, "*": 98.0}}
        shards = self.plan(100.0, recorded)
        skip = next(s for s in shards if any("--skip-file=" in p for p in s.parts))
        assert skip.seconds > 50.0

    def test_should_fail_when_a_file_is_in_no_part(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        real = go_shard_suites.pattern

        def drop_a(prefix: str, suite: str, files: list[str]) -> str:
            return real(prefix, suite, [f for f in files if f != "a_test.go"] or ["z"])

        monkeypatch.setattr(go_shard_suites, "pattern", drop_a)
        with pytest.raises(RuntimeError, match=r"a_test\.go matches 0 parts"):
            self.plan(100.0, {})


class TestCheck:
    def test_should_pass_when_each_file_is_in_one_part(self) -> None:
        a = go_shard_suites.pattern("m", ".", ["a_test.go"])
        b = go_shard_suites.pattern("m", ".", ["b_test.go"])
        both = go_shard_suites.pattern("m", ".", ["a_test.go", "b_test.go"])
        go_shard_suites.check("m", ".", ["a_test.go", "b_test.go"], [a, b], both)

    def test_should_fail_when_a_file_is_in_two_parts(self) -> None:
        a = go_shard_suites.pattern("m", ".", ["a_test.go"])
        with pytest.raises(RuntimeError, match="matches 2 parts"):
            go_shard_suites.check("m", ".", ["a_test.go"], [a, a], a)

    def test_should_fail_when_the_skip_filter_misses_a_file(self) -> None:
        a = go_shard_suites.pattern("m", ".", ["a_test.go"])
        b = go_shard_suites.pattern("m", ".", ["b_test.go"])
        with pytest.raises(RuntimeError, match="not the skip filter"):
            go_shard_suites.check("m", ".", ["a_test.go"], [a], b)


class TestPattern:
    def test_should_match_only_the_files_of_the_suite_folder(self) -> None:
        import re

        pattern = go_shard_suites.pattern("cesium", ".", ["writer_test.go"])
        assert re.search(pattern, "/w/synnax/cesium/writer_test.go")
        assert not re.search(pattern, "/w/synnax/cesium/internal/x/writer_test.go")
        assert not re.search(pattern, "/w/synnax/cesium/writer_test.gox")

    def test_should_match_a_windows_path(self) -> None:
        import re

        pattern = go_shard_suites.pattern("arc/go", "./pkg/a", ["b_test.go"])
        assert re.search(pattern, "C:\\w\\synnax\\arc\\go\\pkg\\a\\b_test.go")
        assert re.search(pattern, "github.com/synnaxlabs/arc/go/pkg/a/b_test.go")
        assert not re.search(pattern, "/w/arc/go/pkg/b_test.go")


class TestListFiles:
    def test_should_leave_out_the_suite_file(self, tmp_path: Path) -> None:
        for name in ("a_test.go", "a.go", "x_suite_test.go", "b_test.go"):
            (tmp_path / name).write_text("")
        assert go_shard_suites.list_files(str(tmp_path)) == ["a_test.go", "b_test.go"]


class TestPlanPlacement:
    def test_should_give_a_slow_file_a_shard_of_its_own(self) -> None:
        files = {".": ["a_test.go", "b_test.go", "c_test.go"]}
        recorded = {".": {"a_test.go": 60.0, "b_test.go": 20.0, "c_test.go": 20.0}}
        shards = go_shard_suites.plan(
            [".", "./x", "./y", "./z"],
            [Time(0.0, 100.0), Time(0.0, 10.0), Time(0.0, 10.0), Time(0.0, 10.0)],
            recorded,
            3,
            2,
            "mod",
            files_of(files),
        )
        slow = next(s for s in shards if any("a_test" in p for p in s.parts))
        assert slow.suites == []
        assert sorted(x for s in shards for x in s.suites) == ["./x", "./y", "./z"]
