#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import fuzz_shards


def write(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)


class TestCountTargets:
    def test_should_count_the_targets_of_each_module(self, tmp_path: Path) -> None:
        for module in ("core", "x/go", "alamos/go"):
            write(tmp_path / module / "go.mod", f"module {module}\n")
        target = "func FuzzRead(f *testing.F) {}\nfunc FuzzWrite(f *testing.F) {}\n"
        write(tmp_path / "core/pkg/a/a_test.go", target)
        write(tmp_path / "core/b_test.go", "func FuzzOpen(f *testing.F) {}\n")
        write(tmp_path / "x/go/c/c_test.go", target)
        write(tmp_path / "x/go/c/c.go", target)
        write(tmp_path / "alamos/go/d_test.go", "// func FuzzOld\nfunc TestD() {}\n")
        assert fuzz_shards.count_targets(tmp_path) == {"core": 3, "x/go": 2}


class TestMatrix:
    def test_should_give_a_small_module_one_shard(self) -> None:
        assert fuzz_shards.matrix({"arc/go": 7}) == [
            {
                "module": "arc/go",
                "artifact": "arc-go",
                "shard": 1,
                "shards": 1,
                "fuzztime": "60s",
            }
        ]

    def test_should_add_shards_as_targets_are_added(self) -> None:
        for count in (1, 56, 57, 702, 2_000):
            shards = fuzz_shards.matrix({"core": count})
            assert [s["shard"] for s in shards] == list(range(1, len(shards) + 1))
            assert {s["shards"] for s in shards} == {len(shards)}
            assert {s["fuzztime"] for s in shards} == {"20s"}
            # A target of Core takes 30 seconds, and the step stops at 35 minutes.
            assert -(-count // len(shards)) * 30 < 30 * 60
