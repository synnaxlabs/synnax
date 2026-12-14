#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "go_shard_suites.sh"

MODULE = "example.com/m"

# Each test binary of the fake module, with the packages it imports.
BINARIES = {
    "": ["fmt"],
    "a": ["example.com/m/b", "example.com/m/c"],
    "a/x": ["example.com/m/a"],
    "b": ["example.com/m/c"],
    "c": [],
    "d": ["example.com/m/a", "example.com/m/b", "example.com/m/c", "example.com/m/e"],
    "e": ["fmt", "os"],
}

# Prints the module path for `go list -m` and the test binaries for `go list -test`,
# with packages that are not test binaries between them.
GO = """#!/usr/bin/env bash
if [ "$2" = "-m" ]; then
    echo "{module}"
    exit 0
fi
cat <<'LIST'
{listing}
LIST
"""


def listing() -> str:
    lines = []
    for path, deps in BINARIES.items():
        pkg = MODULE + ("/" + path if path else "")
        lines.append(pkg)
        lines.append(" ".join([pkg + ".test", *deps]))
    lines.append(MODULE + "/cmd")
    return "\n".join(lines)


def shard(tmp_path: Path, index: int, count: int) -> list[str]:
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir(exist_ok=True)
    tool = bin_dir / "go"
    tool.write_text(GO.format(module=MODULE, listing=listing()))
    tool.chmod(0o755)
    result = subprocess.run(
        [str(SCRIPT), str(index), str(count)],
        cwd=tmp_path,
        env={**os.environ, "PATH": f"{bin_dir}:{os.environ['PATH']}"},
        capture_output=True,
        text=True,
        check=True,
    )
    return result.stdout.split()


class TestGoShardSuites:
    """Tests for splitting the suites of a Go module into shards."""

    def test_should_give_every_suite_to_one_shard(self, tmp_path: Path) -> None:
        for count in (1, 2, 3, 4):
            shards = [shard(tmp_path, i, count) for i in range(1, count + 1)]
            suites = [s for part in shards for s in part]
            assert sorted(suites) == sorted("./" + p if p else "." for p in BINARIES)

    def test_should_keep_path_order(self, tmp_path: Path) -> None:
        suites = [s for i in (1, 2, 3) for s in shard(tmp_path, i, 3)]
        assert suites == [".", "./a", "./a/x", "./b", "./c", "./d", "./e"]

    def test_should_map_the_module_root_to_a_dot(self, tmp_path: Path) -> None:
        assert shard(tmp_path, 1, 1)[0] == "."

    def test_should_split_by_module_imports(self, tmp_path: Path) -> None:
        assert shard(tmp_path, 1, 2) == [".", "./a", "./a/x", "./b"]
        assert shard(tmp_path, 2, 2) == ["./c", "./d", "./e"]

    def test_should_fail_without_two_arguments(self, tmp_path: Path) -> None:
        result = subprocess.run(
            [str(SCRIPT), "1"], cwd=tmp_path, capture_output=True, text=True
        )
        assert result.returncode == 2
