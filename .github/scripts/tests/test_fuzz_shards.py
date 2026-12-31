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

import fuzz_shards


def targets(count: int) -> list[fuzz_shards.Target]:
    return [("./pkg", f"FuzzTarget{i:04}") for i in range(count)]


class TestGroup:
    def test_sorts_the_targets_of_each_module(self) -> None:
        """Should name each target by its package in the nearest module."""
        assert fuzz_shards.group(
            [
                "x/go/b/b_test.go:func FuzzB(f *testing.F) {",
                "x/go/a/a_test.go:func FuzzA(f *testing.F) {",
                "core/core_test.go:func FuzzRoot(f *testing.F) {",
            ],
            ["core", "x/go"],
        ) == {
            "core": [("./.", "FuzzRoot")],
            "x/go": [("./a", "FuzzA"), ("./b", "FuzzB")],
        }

    def test_skips_a_line_that_is_no_target(self) -> None:
        """Should ignore a function whose name only starts like a target."""
        assert fuzz_shards.group(["x/go/a_test.go:func Fuzz()"], ["x/go"]) == {}

    def test_refuses_a_target_outside_a_module(self) -> None:
        """Should fail when no module can run a target."""
        with pytest.raises(ValueError, match="is in no Go module"):
            fuzz_shards.group(["lost/a_test.go:func FuzzA(f *testing.F) {"], ["core"])


class TestMatrix:
    def test_adds_a_shard_when_the_targets_outgrow_the_time(self) -> None:
        """Should add a shard for the first target that does not fit."""
        assert fuzz_shards.shard_count("core", 60) == 1
        assert fuzz_shards.shard_count("core", 61) == 2

    def test_gives_each_shard_a_row(self) -> None:
        """Should give each row what the workflow needs to run the shard."""
        assert fuzz_shards.matrix({"x/go": targets(26)}) == [
            {
                "module": "x/go",
                "artifact": "x-go",
                "shard": shard,
                "shards": 2,
                "fuzztime": "60s",
            }
            for shard in (1, 2)
        ]


class TestBlock:
    @pytest.mark.parametrize("count", [1, 60, 61, 702])
    def test_runs_each_target_once_and_in_time(self, count: int) -> None:
        """Should split all targets, with no shard above the time limit."""
        all_targets = targets(count)
        shards = fuzz_shards.shard_count("core", count)
        blocks = [
            fuzz_shards.block(all_targets, shard, shards)
            for shard in range(1, shards + 1)
        ]
        assert [target for block in blocks for target in block] == all_targets
        assert max(len(block) for block in blocks) <= 60


class TestFind:
    def test_finds_the_modules_of_the_repo(self) -> None:
        """Should find the targets of each Go module that has some."""
        found = fuzz_shards.find()
        assert {"arc/go", "cesium", "core", "x/go"} <= found.keys()
        assert all(found.values())

    def test_finds_the_same_targets_from_a_module_folder(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should not depend on the folder that the workflow step runs in."""
        found = fuzz_shards.find()
        monkeypatch.chdir(Path(__file__).parents[3] / "core")
        assert fuzz_shards.find() == found


class TestMain:
    def test_prints_the_targets_of_each_planned_shard(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should list every target of the repo once over the planned shards."""
        fuzz_shards.main(["matrix"])
        printed = []
        for row in json.loads(capsys.readouterr().out):
            args = ["targets", row["module"], str(row["shard"]), str(row["shards"])]
            fuzz_shards.main(args)
            printed += [
                (row["module"], *line.split())
                for line in capsys.readouterr().out.splitlines()
            ]
        assert printed == [
            (module, *target)
            for module, found in fuzz_shards.find().items()
            for target in found
        ]

    def test_shows_the_usage_for_unknown_arguments(self) -> None:
        """Should stop with the usage when the arguments fit no command."""
        with pytest.raises(SystemExit, match=r"Usage: fuzz_shards\.py matrix"):
            fuzz_shards.main([])
