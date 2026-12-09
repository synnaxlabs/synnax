#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re

import pytest

from compare_go_bench import (
    Measure,
    Package,
    parse,
    pattern,
    regressed,
    table,
    unmeasured,
)

PAIR = """goos: linux
,base.txt,,head.txt,,,
,sec/op,CI,sec/op,CI,vs base,P
OrcTable/read/keys=1-8,1e-06,0%,1.05e-06,1%,+5.00%,p=0.000 n=10
OrcTable/read/keys=100-8,,,2e-05,0%
geomean,1e-06,,1.05e-06,,+5.00%,

,base.txt,,head.txt,,,
,allocs/op,CI,allocs/op,CI,vs base,P
OrcTable/read/keys=1-8,5,0%,6,0%,+20.00%,p=0.000 n=10
geomean,5,,6,,+20.00%,
"""

HEAD = """,head.txt,
,B/op,CI
OrcTable/read/keys=1-8,220,0%
"""


class TestParse:
    """Tests for reading a benchstat CSV report."""

    def test_should_read_the_medians_and_p_of_a_pair(self) -> None:
        found = parse(PAIR)
        assert found["OrcTable/read/keys=1"]["sec/op"] == Measure(1e-06, 1.05e-06, 0.0)
        assert found["OrcTable/read/keys=1"]["allocs/op"] == Measure(5, 6, 0.0)

    def test_should_read_a_benchmark_the_base_lacks_as_new(self) -> None:
        assert parse(PAIR)["OrcTable/read/keys=100"]["sec/op"] == Measure(
            None, 2e-05, 1.0
        )

    def test_should_read_a_head_file_alone_as_new(self) -> None:
        assert parse(HEAD)["OrcTable/read/keys=1"]["B/op"] == Measure(None, 220, 1.0)


class TestRegressed:
    """Tests for the gate of each unit."""

    @pytest.mark.parametrize(
        ("unit", "measure", "expected"),
        [
            ("allocs/op", Measure(5, 6, 0.0), True),
            ("allocs/op", Measure(6991, 6992, 0.0), True),
            ("allocs/op", Measure(6991, 6992, 0.4), False),
            ("allocs/op", Measure(6991, 6991.5, 0.2), False),
            ("allocs/op", Measure(5, 5, 0.0), False),
            ("allocs/op", Measure(6, 5, 0.0), False),
            ("sec/op", Measure(1e-06, 1.05e-06, 0.01), True),
            ("sec/op", Measure(1e-06, 1.05e-06, 0.06), False),
            ("sec/op", Measure(1e-06, 1.015e-06, 0.0), False),
            ("sec/op", Measure(1e-07, 1.15e-07, 0.0), False),
            ("B/op", Measure(1000, 1030, 0.0), True),
            ("B/op", Measure(1000, 1015, 0.0), False),
            ("B/op", Measure(100, 110, 0.0), False),
            ("B/op", Measure(None, 110, 0.0), False),
        ],
    )
    def test_should_apply_the_gate(
        self, unit: str, measure: Measure, expected: bool
    ) -> None:
        assert regressed(unit, measure) is expected


class TestPattern:
    """Tests for the -bench pattern that reruns one benchmark."""

    def test_should_anchor_each_level(self) -> None:
        assert pattern("OrcTable/size=small/keys=1") == (
            "^BenchmarkOrcTable$/^size=small$/^keys=1$"
        )

    def test_should_escape_regex_characters(self) -> None:
        level = pattern("Search/term=a.b")
        assert level.split("/")[1] == f"^{re.escape('term=a.b')}$"


class TestPackage:
    """Tests for the file name of a package."""

    def test_should_name_the_module_and_package(self) -> None:
        pkg = Package("core", "./pkg/service/channel", "^Benchmark$")
        assert pkg.id == "core_pkg_service_channel"


class TestUnmeasured:
    """Tests for the packages that the head did not measure."""

    def test_lists_a_package_with_no_benchmark(self) -> None:
        assert unmeasured({"a": {}}) == ["a"]

    def test_lists_a_package_with_only_base_measures(self) -> None:
        found = {"X": {"sec/op": Measure(1.0, None, 1.0)}}
        assert unmeasured({"a": found}) == ["a"]

    def test_skips_a_package_with_a_head_measure(self) -> None:
        found = {"X": {"sec/op": Measure(None, 1.0, 1.0)}}
        assert unmeasured({"a": found}) == []


class TestTable:
    """Tests for the Markdown report."""

    def test_should_list_regressions_first_in_bold(self) -> None:
        report = table(
            {
                "gorp": {
                    "A": {"allocs/op": Measure(5, 5, 1.0)},
                    "B": {"allocs/op": Measure(5, 6, 0.0)},
                }
            }
        )
        rows = [line for line in report.splitlines() if line.startswith("| `")]
        assert "`B`" in rows[0]
        assert "**5 → 6 (+20.0%)**" in rows[0]
        assert "`A`" in rows[1]
