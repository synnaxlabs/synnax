#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import sys
from pathlib import Path

import pytest

from phase_table import UNCHECKED, Phase, check, main, parse

HEADER = """## 5 Implementation phases

| Phase | Scope                        | Touches                        | Depends on |
| ----- | ---------------------------- | ------------------------------ | ---------- |
"""


def table(*rows: str) -> str:
    return HEADER + "\n".join(rows) + "\n\n## 6 Resolved decisions\n"


class TestParse:
    """Tests for reading the phase table out of an RFC."""

    def test_should_parse_every_column(self) -> None:
        """Should return one phase per row with paths and dependencies split."""
        rfc = table(
            "| 1 | Add the `foo` codec | `core/pkg/foo` | - |",
            "| 2 | Read `foo` in the clients | `client/ts`, `client/py` | 1 |",
            "| 3 | Remove the old reader | `core/pkg/old` | 1, 2 |",
        )
        assert parse(rfc) == [
            Phase(
                number=1,
                scope="Add the `foo` codec",
                touches=["core/pkg/foo"],
                depends_on=[],
            ),
            Phase(
                number=2,
                scope="Read `foo` in the clients",
                touches=["client/ts", "client/py"],
                depends_on=[1],
            ),
            Phase(
                number=3,
                scope="Remove the old reader",
                touches=["core/pkg/old"],
                depends_on=[1, 2],
            ),
        ]

    def test_should_keep_escaped_pipes_in_a_cell(self) -> None:
        """Should read an escaped pipe as text and drop its escape."""
        rfc = table(r"| 1 | Add `a \| b` support | `core` | - |")
        assert parse(rfc)[0].scope == "Add `a | b` support"

    def test_should_stop_at_the_first_line_after_the_table(self) -> None:
        """Should ignore a later table with a different header."""
        rfc = table("| 1 | Add the codec | `core` | - |") + "| a | b |\n"
        assert len(parse(rfc)) == 1

    @pytest.mark.parametrize("touches", ["-", "`core`"])
    def test_should_leave_out_a_withdrawn_phase(self, touches: str) -> None:
        """Should keep the numbers of the other phases, with or without a path."""
        rfc = table(
            "| 1 | Add the codec | `core` | - |",
            f"| 2 | Withdrawn (§2.7) | {touches} | - |",
            "| 3 | Add the reader | `client/ts` | 1 |",
        )
        assert [(p.number, p.depends_on) for p in parse(rfc)] == [(1, []), (3, [1])]

    @pytest.mark.parametrize(
        ("markdown", "error"),
        [
            ("# 1 Title\n", "want one phase table, found 0"),
            (HEADER + HEADER, "want one phase table, found 2"),
            (table(), "the phase table has no rows"),
            (
                HEADER.replace("| ----- |", "text |", 1)
                + "| 1 | Add the codec | `core` | - |\n",
                "no separator row",
            ),
            (HEADER.split("| -----")[0], "no separator row"),
            (table("| 2 | Add the codec | `core` | - |"), "phase is '2'"),
            (table("| 1 | Add the codec | `core` |"), "want 4 cells, got 3"),
            (table("| 1 |  | `core` | - |"), "scope is empty"),
            (table(f"| 1 | {'a' * 61} | `core` | - |"), "over 60 characters"),
            (table("| 1 | Add the codec. | `core` | - |"), "ends in a period"),
            (table("| 1 | Add the codec | core | - |"), "backticked paths"),
            (table("| 1 | Add the codec | - | - |"), "backticked paths"),
            (table("| 1 | Withdrawn | core | - |"), "backticked paths"),
            (table("| 2 | Withdrawn | - | - |"), "phase is '2'"),
            (
                table(
                    "| 1 | Withdrawn | - | - |",
                    "| 2 | Add the codec | `core` | 1 |",
                ),
                "phase 2: depends on withdrawn phase 1",
            ),
            (table("| 1 | Add the codec | `core` | 1 |"), "not an earlier phase"),
            (table("| 1 | Add the codec | `core` |  |"), "not an earlier phase"),
        ],
    )
    def test_should_reject_a_malformed_table(self, markdown: str, error: str) -> None:
        """Should raise an error that names the problem."""
        with pytest.raises(ValueError, match=error):
            parse(markdown)

    def test_should_report_every_error_at_once(self) -> None:
        """Should list the errors of all rows, not only the first."""
        rfc = table(
            "| 1 | Add the codec | `core` | 2 |",
            "| 2 | Add the reader | core | - |",
        )
        with pytest.raises(ValueError, match=r"(?s)phase 1: .*\nphase 2: "):
            parse(rfc)


VALID = table("| 1 | Add the codec | `core` | - |")
INVALID = table("| 1 | Add the codec | core | - |")


class TestCheck:
    """Tests for checking the phase tables of many RFCs."""

    @pytest.mark.parametrize(
        ("name", "markdown"),
        [
            ("0200-valid.md", VALID),
            ("0201-no-table.md", "# 201 Title\n\n| a | b |\n| - | - |\n"),
            (UNCHECKED, INVALID),
        ],
    )
    def test_should_accept_an_rfc(
        self, tmp_path: Path, name: str, markdown: str
    ) -> None:
        """Should accept a valid table, no table, and the unchecked RFC."""
        rfc = tmp_path / name
        rfc.write_text(markdown, encoding="utf-8")
        assert check([rfc]) == []

    def test_should_name_each_rfc_with_errors(self, tmp_path: Path) -> None:
        """Should go on after the first RFC that has an error."""
        first = tmp_path / "0200-first.md"
        first.write_text(INVALID, encoding="utf-8")
        second = tmp_path / "0201-wrong-header.md"
        second.write_text(VALID.replace("Depends on", "Needs"), encoding="utf-8")
        assert check([first, second]) == [
            f"{first}:\nphase 1: touches must be backticked paths",
            f"{second}:\nwant one phase table, found 0",
        ]


class TestMain:
    """Tests for the --check flag."""

    @pytest.mark.parametrize(
        ("markdown", "code"),
        [(VALID, None), (INVALID, "touches must be backticked paths")],
    )
    def test_should_exit_with_the_errors(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        markdown: str,
        code: str | None,
    ) -> None:
        """Should exit with no error only when each table is valid."""
        rfc = tmp_path / "0200-title.md"
        rfc.write_text(markdown, encoding="utf-8")
        monkeypatch.setattr(sys, "argv", ["phase_table.py", "--check", str(rfc)])
        with pytest.raises(SystemExit) as exit_info:
            main()
        if code is None:
            assert exit_info.value.code is None
        else:
            assert code in str(exit_info.value.code)
