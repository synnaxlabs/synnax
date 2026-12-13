#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
import threading
from collections.abc import Callable
from pathlib import Path

import pytest

import go_build_suites


class FakeGo:
    """Records each command and fails the builds of the given suites."""

    def __init__(self, failing: tuple[str, ...] = ()) -> None:
        self.commands: list[list[str]] = []
        self.failing = failing
        self.lock = threading.Lock()

    def __call__(self, command: list[str]) -> subprocess.CompletedProcess[str]:
        with self.lock:
            self.commands.append(command)
        failed = command[-1] in self.failing
        return subprocess.CompletedProcess(
            command, 1 if failed else 0, "boom\n" if failed else ""
        )


def ticking(step: float) -> Callable[[], float]:
    now = [0.0]
    lock = threading.Lock()

    def clock() -> float:
        with lock:
            now[0] += step
            return now[0]

    return clock


class TestBinary:
    def test_names_the_binary_after_the_folder(self) -> None:
        assert go_build_suites.binary("./pkg/api") == "pkg/api/api.test"

    def test_names_the_root_suite_after_the_current_folder(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        folder = tmp_path / "core"
        folder.mkdir()
        monkeypatch.chdir(folder)
        assert go_build_suites.binary(".") == "core.test"


class TestCommand:
    def test_builds_the_suite_with_the_flags(self) -> None:
        command = go_build_suites.command("./pkg/a", ["-cover", "-ldflags=-s -w"])
        assert command == [
            "go",
            "test",
            "-c",
            "-o",
            "pkg/a/a.test",
            "-cover",
            "-ldflags=-s -w",
            "./pkg/a",
        ]


class TestBuildAll:
    def test_yields_the_results_in_the_order_of_the_suites(self) -> None:
        suites = [f"./s{i}" for i in range(6)]
        results = go_build_suites.build_all(suites, [], 2, FakeGo())
        assert [r.suite for r in results] == suites

    def test_builds_the_first_suite_before_the_others(self) -> None:
        go = FakeGo()
        list(go_build_suites.build_all(["./a", "./b", "./c"], [], 2, go))
        assert go.commands[0][-1] == "./a"
        assert sorted(c[-1] for c in go.commands[1:]) == ["./b", "./c"]

    def test_yields_the_first_result_before_the_next_build_starts(self) -> None:
        go = FakeGo()
        results = go_build_suites.build_all(["./a", "./b"], [], 2, go)
        assert next(results).suite == "./a"
        assert [c[-1] for c in go.commands] == ["./a"]

    def test_times_each_build(self) -> None:
        results = go_build_suites.build_all(["./a"], [], 1, FakeGo(), ticking(2.5))
        assert next(results).seconds == 2.5

    def test_keeps_the_output_of_a_failed_build(self) -> None:
        go = FakeGo(("./b",))
        results = list(go_build_suites.build_all(["./a", "./b"], [], 2, go))
        assert [r.built for r in results] == [True, False]
        assert results[1].output == "boom\n"

    def test_builds_nothing_without_suites(self) -> None:
        go = FakeGo()
        assert list(go_build_suites.build_all([], [], 2, go)) == []
        assert go.commands == []


def test_line_holds_the_suite_and_its_seconds() -> None:
    result = go_build_suites.Result("./a", 1.25, "", True)
    assert go_build_suites.line(result) == "./a\t1.2\n"


class TestMain:
    def test_writes_the_times_and_passes(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        out = tmp_path / "times" / "1.tsv"
        go = FakeGo()
        argv = ["--jobs=2", f"--times={out}", "--flag=-race", "./a", "./b"]
        assert go_build_suites.main(argv, go) == 0
        assert [line.split("\t")[0] for line in out.read_text().splitlines()] == [
            "./a",
            "./b",
        ]
        assert all("-race" in c for c in go.commands)
        assert "Compiled a/a.test" in capsys.readouterr().out

    def test_fails_when_a_suite_does_not_build(
        self, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert go_build_suites.main(["./a", "./b"], FakeGo(("./a",))) == 1
        out = capsys.readouterr().out
        assert "Failed to compile ./a:\nboom" in out
        assert "Compiled b/b.test" in out

    def test_rejects_fewer_than_one_job(self) -> None:
        with pytest.raises(SystemExit):
            go_build_suites.main(["--jobs=0", "./a"], FakeGo())

    def test_keeps_each_time_and_log_line_before_the_next_build_returns(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        out = tmp_path / "1.tsv"
        seen: list[tuple[str, str]] = []
        go = FakeGo()

        def runner(command: list[str]) -> subprocess.CompletedProcess[str]:
            if command[-1] == "./b":
                text = out.read_text() if out.exists() else ""
                seen.append((text, capsys.readouterr().out))
            return go(command)

        assert go_build_suites.main([f"--times={out}", "./a", "./b"], runner) == 0
        assert seen[0][0].startswith("./a\t")
        assert "Compiled a/a.test" in seen[0][1]

    def test_leaves_a_failed_suite_out_of_the_times(self, tmp_path: Path) -> None:
        out = tmp_path / "1.tsv"
        go_build_suites.main([f"--times={out}", "./a", "./b"], FakeGo(("./b",)))
        assert [ln.split("\t")[0] for ln in out.read_text().splitlines()] == ["./a"]
