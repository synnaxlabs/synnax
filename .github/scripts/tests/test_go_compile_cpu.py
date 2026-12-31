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

import go_compile_cpu
from go_compile_cpu import Action

MINUTE = go_compile_cpu.NS_PER_MINUTE


def build(package: str, user: int, sys: int | None = None) -> Action:
    action: Action = {"Mode": "build", "Package": package, "CmdUser": user}
    if sys is not None:
        action["CmdSys"] = sys
    return action


class TestCompileNs:
    def test_sums_user_and_system_time(self) -> None:
        totals = go_compile_cpu.compile_ns([build("a", 3, 2)])
        assert totals == {"a": 5}

    def test_counts_a_missing_time_as_zero(self) -> None:
        cached: Action = {"Mode": "build", "Package": "a"}
        totals = go_compile_cpu.compile_ns([cached, build("b", 4)])
        assert totals == {"a": 0, "b": 4}

    def test_folds_test_variants_into_the_package(self) -> None:
        actions = [build("a", 1), build("a [a.test]", 2), build("a_test [a.test]", 4)]
        assert go_compile_cpu.compile_ns(actions) == {"a": 3, "a_test": 4}

    def test_skips_actions_other_than_build(self) -> None:
        actions: list[Action] = [
            {"Mode": "link", "Package": "a", "CmdUser": 9},
            {"Mode": "vet", "Package": "a", "CmdUser": 9},
            build("a", 1),
        ]
        assert go_compile_cpu.compile_ns(actions) == {"a": 1}


class TestReport:
    def test_reports_each_graph_the_total_and_the_prefix(self) -> None:
        graphs = {
            "one": go_compile_cpu.compile_ns([build("x/a", 6 * MINUTE)]),
            "two": go_compile_cpu.compile_ns([build("y/b", 3 * MINUTE)]),
        }
        out = go_compile_cpu.report(graphs, "x/", 20)
        assert "| one | 6.0 |" in out
        assert "| two | 3.0 |" in out
        assert "| All | 9.0 |" in out
        assert "| All, `x/` only | 6.0 |" in out

    def test_sums_a_package_across_graphs(self) -> None:
        graphs = {
            "one": go_compile_cpu.compile_ns([build("a", MINUTE)]),
            "two": go_compile_cpu.compile_ns([build("a", 2 * MINUTE)]),
        }
        assert "| `a` | 3.0 |" in go_compile_cpu.report(graphs, "a", 20)

    def test_lists_only_the_top_packages(self) -> None:
        actions = [build(p, n * MINUTE) for p, n in [("a", 1), ("b", 3), ("c", 2)]]
        out = go_compile_cpu.report({"g": go_compile_cpu.compile_ns(actions)}, "", 2)
        assert "| `b` | 3.0 |\n| `c` | 2.0 |\n" in out
        assert "`a`" not in out


def test_main_reads_each_graph(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    graph = tmp_path / "ag.json"
    graph.write_text(json.dumps([build("github.com/synnaxlabs/a", MINUTE, MINUTE)]))
    assert go_compile_cpu.main([str(graph)]) == 0
    out = capsys.readouterr().out
    assert "| All, `github.com/synnaxlabs/` only | 2.0 |" in out
