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
            ("unary", "h1", 0, 0, 1, "base", "fiber"),
            ("unary", "h1", 0, 0, 1, "head", "nethttp"),
            ("unary", "h1", 0, 0, 16, "head", "nethttp"),
        ]
        assert len(cases[("unary", "h1", 0, 0, 1, "head", "nethttp")]) == 2

    def test_groups_by_round_trip_and_connection_limit(self) -> None:
        cases = parse(
            [
                result("head", 10, 50, proto="alpn") + " rtt_ms=50 conns=6",
                result("head", 10, 50, proto="alpn") + " rtt_ms=0 conns=6",
            ]
        )
        assert sorted(cases) == [
            ("unary", "alpn", 0, 6, 1, "head", "nethttp"),
            ("unary", "alpn", 50, 6, 1, "head", "nethttp"),
        ]

    def test_groups_by_mode(self) -> None:
        cases = parse(
            [
                result("head", 10, 50) + " mode=echo",
                result("head", 10, 50) + " mode=write",
                result("head", 10, 50),
            ]
        )
        assert sorted(cases) == [
            ("echo", "h1", 0, 0, 1, "head", "nethttp"),
            ("unary", "h1", 0, 0, 1, "head", "nethttp"),
            ("write", "h1", 0, 0, 1, "head", "nethttp"),
        ]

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
            table(cases)[2]
            == "| unary | h1 | 0 | - | 1 | head | nethttp | - | 20 | 40 | 50 | 90 "
            "| 1020 |"
        )

    def test_reports_the_versions_the_server_chose(self) -> None:
        cases = parse(
            [
                result("head", 10, 50) + " negotiated=h2 conns=6",
                result("head", 10, 50) + " negotiated=h1 conns=6",
            ]
        )
        assert table(cases)[2].split(" | ")[3:8] == [
            "6",
            "1",
            "head",
            "nethttp",
            "h1,h2",
        ]

    def test_rounds_the_median_of_an_even_count(self) -> None:
        cases = parse([result("head", 10, 50), result("head", 13, 50)])
        assert table(cases)[2].split(" | ")[8] == "12"

    def test_sorts_cases(self) -> None:
        cases = parse(
            [
                result("head", 1, 1, proto="h2c"),
                result("head", 1, 1, clients=64),
                result("base", 1, 1, clients=64),
                result("head", 1, 1, clients=16),
            ]
        )
        assert [line.split(" | ")[4:7] for line in table(cases)[2:]] == [
            ["16", "head", "nethttp"],
            ["64", "base", "nethttp"],
            ["64", "head", "nethttp"],
            ["1", "head", "nethttp"],
        ]


class TestMain:
    def test_prints_the_table(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        path = tmp_path / "results.txt"
        path.write_text(result("head", 10, 50) + "\n")
        assert main([str(path)]) == 0
        assert (
            capsys.readouterr()
            .out.splitlines()[2]
            .startswith("| unary | h1 | 0 | - | 1 | head")
        )
