#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest

from check_dead_code_py import Finding, compare, parse, roots, to_baseline


def finding(path: str, message: str, line: int = 1) -> Finding:
    return Finding(path=path, line=line, message=message)


class TestRoots:
    def test_should_drop_members_another_member_holds(self, tmp_path: Path) -> None:
        (tmp_path / "pyproject.toml").write_text(
            '[tool.uv.workspace]\nmembers = ["x/py", "scripts/common", "scripts"]\n'
        )
        assert roots(tmp_path) == ["scripts", "x/py"]


class TestParse:
    def test_should_read_each_finding(self) -> None:
        output = (
            "x/py/a.py:4: unused import 'os' (90% confidence)\n"
            "x/py/a.py:9: unreachable code after 'return' (100% confidence, 2 lines)\n"
        )
        assert parse(output) == [
            finding("x/py/a.py", "unused import 'os'", 4),
            finding("x/py/a.py", "unreachable code after 'return'", 9),
        ]

    def test_should_fail_on_an_unexpected_line(self) -> None:
        with pytest.raises(ValueError, match="unexpected vulture output"):
            parse("Traceback (most recent call last):\n")


class TestCompare:
    def test_should_ignore_line_moves(self) -> None:
        baseline = {"a.py": ["unused variable 'x'"]}
        found = [finding("a.py", "unused variable 'x'", 40)]
        assert compare(found, baseline) == ([], [])

    def test_should_count_repeated_findings(self) -> None:
        baseline = {"a.py": ["unused variable 'x'"]}
        found = [
            finding("a.py", "unused variable 'x'", 1),
            finding("a.py", "unused variable 'x'", 2),
        ]
        assert compare(found, baseline) == ([found[1]], [])

    def test_should_report_gone_entries(self) -> None:
        baseline = {"a.py": ["unused variable 'x'", "unused variable 'y'"]}
        found = [finding("a.py", "unused variable 'x'")]
        assert compare(found, baseline) == ([], ["a.py: unused variable 'y'"])


class TestToBaseline:
    def test_should_group_sorted_messages_by_path(self) -> None:
        found = [finding("b.py", "m"), finding("a.py", "z"), finding("a.py", "k")]
        assert to_baseline(found) == {"a.py": ["k", "z"], "b.py": ["m"]}
