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

from summarize_go_http_bench import main, parse, table


def result(
    side: str,
    p50: int,
    p100: int,
    proto: str = "h1",
    variant: str = "nethttp",
    clients: int = 1,
) -> str:
    return (
        f"side={side} variant={variant} proto={proto} clients={clients} calls=10 "
        f"p50_us={p50} p99_us={p50 * 2} p100_us={p100} rps={1000 + p50}"
    )


class TestParse:
    def test_groups_rounds_by_case(self) -> None:
        cases = parse(
            [
                result("base", 10, 50, variant="fiber"),
                result("head", 12, 60),
                result("head", 14, 70),
                result("head", 14, 70, clients=16),
                "",
            ]
        )
        assert sorted(cases) == [
            ("h1", "base", "fiber", 1),
            ("h1", "head", "nethttp", 1),
            ("h1", "head", "nethttp", 16),
        ]
        assert len(cases[("h1", "head", "nethttp", 1)]) == 2

    def test_rejects_a_line_with_a_missing_field(self) -> None:
        with pytest.raises(KeyError):
            parse(["side=head proto=h1 clients=1"])


class TestTable:
    def test_reports_medians_and_the_worst_p100(self) -> None:
        cases = parse(
            [
                result("head", 10, 50),
                result("head", 20, 90),
                result("head", 31, 40),
            ]
        )
        assert (
            table(cases)[2] == "| h1 | head | nethttp | 1 | 20 | 40 | 50 | 90 | 1020 |"
        )

    def test_rounds_the_median_of_an_even_count(self) -> None:
        cases = parse([result("head", 10, 50), result("head", 13, 50)])
        assert table(cases)[2].split(" | ")[4] == "12"

    def test_sorts_cases(self) -> None:
        cases = parse(
            [
                result("head", 1, 1, proto="h2c"),
                result("head", 1, 1, clients=64),
                result("base", 1, 1, clients=64),
                result("head", 1, 1, clients=16),
            ]
        )
        assert [line.split(" | ")[:4] for line in table(cases)[2:]] == [
            ["| h1", "base", "nethttp", "64"],
            ["| h1", "head", "nethttp", "16"],
            ["| h1", "head", "nethttp", "64"],
            ["| h2c", "head", "nethttp", "1"],
        ]


class TestMain:
    def test_prints_the_table(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        path = tmp_path / "results.txt"
        path.write_text(result("head", 10, 50) + "\n")
        assert main([str(path)]) == 0
        assert capsys.readouterr().out.splitlines()[2].startswith("| h1 | head")
