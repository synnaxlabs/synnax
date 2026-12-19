#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import re
import stat
from pathlib import Path

import pytest

from compare_go_bench import (
    Measure,
    Package,
    main,
    parse,
    pattern,
    regressed,
    table,
    unmeasured,
    value,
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

    def test_should_skip_a_unit_outside_the_gate(self) -> None:
        assert parse(",head.txt,\n,MB/s,CI\nOrcTable-8,5,0%\n") == {}


class TestRegressed:
    """Tests for the gate of each unit."""

    @pytest.mark.parametrize(
        ("unit", "measure", "expected"),
        [
            ("allocs/op", Measure(5, 6, 0.0), True),
            ("allocs/op", Measure(25, 26, 0.0), True),
            ("allocs/op", Measure(7316, 7360, 0.0), True),
            ("allocs/op", Measure(7316, 7340, 0.0), False),
            ("allocs/op", Measure(7316, 7325, 0.0), False),
            ("allocs/op", Measure(365469, 366392, 0.0), False),
            ("allocs/op", Measure(6991, 6992, 0.0), False),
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
            },
            [],
        )
        rows = [line for line in report.splitlines() if line.startswith("| `")]
        assert "`B`" in rows[0]
        assert "**5 → 6 (+20.0%)**" in rows[0]
        assert "`A`" in rows[1]

    def test_should_name_the_skipped_packages(self) -> None:
        report = table({}, [Package("core", "./pkg/x", "^BenchmarkX$")])
        assert "Skipped, with the same test binary in base and head: `core_pkg_x`." in (
            report
        )


class TestValue:
    """Tests for the format of one measure."""

    @pytest.mark.parametrize(
        ("unit", "v", "expected"),
        [
            ("sec/op", 2.5, "2.5 s"),
            ("sec/op", 3e-3, "3 ms"),
            ("sec/op", 4e-6, "4 µs"),
            ("sec/op", 5e-9, "5 ns"),
            ("B/op", 220.0, "220 B"),
            ("allocs/op", 6991.5, "6991.5"),
            ("allocs/op", None, "-"),
        ],
    )
    def test_should_format_each_unit(
        self, unit: str, v: float | None, expected: str
    ) -> None:
        assert value(unit, v) == expected


GO = """#!/bin/sh
# go test -c -trimpath -o OUT -ldflags=... PKG, run in the module of a checkout.
[ "$3" = -trimpath ] || exit 1
echo "$(basename "$(dirname "$PWD")") $6" >> "{log}"
if [ -e broken ]; then echo "build failed" >&2; exit 1; fi
if [ -e empty ]; then exit 0; fi
cp bench.sh "$5"
chmod +x "$5"
"""

BENCH = """#!/bin/sh
echo "{checkout} $*" >> "{log}"
echo "BenchmarkX-8 100 1000 ns/op 10 B/op 2 allocs/op"
exit {code}
"""

BENCHSTAT = """#!/bin/sh
echo "$*" >> "{log}"
cat "{csv}"
"""

EQUAL = """,base.txt,,head.txt,,,
,allocs/op,CI,allocs/op,CI,vs base,P
X-8,2,0%,2,0%,~,p=1.000 n=10
"""

WORSE = """,base.txt,,head.txt,,,
,allocs/op,CI,allocs/op,CI,vs base,P
X-8,2,0%,3,0%,+50.00%,p=0.000 n=10
"""


class Bench:
    """Two checkouts of one module, with a fake go, test binary, and benchstat on
    PATH."""

    def __init__(self, tmp: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        self.tmp = tmp
        self.log = tmp / "runs.log"
        self.stat_log = tmp / "benchstat.log"
        self.csv = tmp / "report.csv"
        self.csv.write_text(EQUAL)
        self.summary = tmp / "summary.md"
        tools = tmp / "tools"
        tools.mkdir()
        self.build_log = tmp / "builds.log"
        self.script(tools / "go", GO.format(log=self.build_log))
        self.script(
            tools / "benchstat", BENCHSTAT.format(log=self.stat_log, csv=self.csv)
        )
        monkeypatch.setenv("PATH", f"{tools}{os.pathsep}{os.environ['PATH']}")
        monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(self.summary))
        self.manifest = tmp / "manifest.json"
        self.manifest.write_text(
            json.dumps([{"module": "m", "package": ".", "bench": "^BenchmarkX$"}])
        )
        for checkout in ("base", "head"):
            self.module(checkout).mkdir(parents=True)
            self.binary(checkout, 0)

    @staticmethod
    def script(path: Path, text: str) -> None:
        path.write_text(text)
        path.chmod(path.stat().st_mode | stat.S_IEXEC)

    def module(self, checkout: str) -> Path:
        return self.tmp / checkout / "m"

    def binary(self, checkout: str, code: int) -> None:
        text = BENCH.format(checkout=checkout, log=self.log, code=code)
        self.script(self.module(checkout) / "bench.sh", text)

    def run(self, *flags: str) -> int:
        dirs = [str(self.tmp / d) for d in ("base", "head", "out")]
        return main([*dirs, "--manifest", str(self.manifest), "--rounds", "2", *flags])

    def runs(self) -> list[str]:
        return self.log.read_text().splitlines()

    def builds(self) -> list[str]:
        return self.build_log.read_text().splitlines()


@pytest.fixture
def bench(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Bench:
    return Bench(tmp_path, monkeypatch)


class TestMain:
    """Tests for a full run of the gate against fake tools."""

    def test_should_pass_and_write_the_summary_when_nothing_regresses(
        self, bench: Bench
    ) -> None:
        assert bench.run() == 0
        assert "## Go benchmarks" in bench.summary.read_text()
        assert bench.stat_log.read_text().count(".txt") == 2

    def test_should_alternate_the_checkout_that_runs_first(self, bench: Bench) -> None:
        bench.run()
        assert [r.split()[0] for r in bench.runs()] == ["base", "head", "head", "base"]

    def test_should_link_each_round_with_a_new_layout(self, bench: Bench) -> None:
        bench.run("--seed", "7")
        assert bench.builds() == [
            "base -ldflags=-randlayout=7",
            "head -ldflags=-randlayout=7",
            "head -ldflags=-randlayout=8",
            "base -ldflags=-randlayout=8",
        ]

    def test_should_pick_a_new_layout_in_each_job(self, bench: Bench) -> None:
        bench.run()
        first = bench.builds()
        bench.build_log.unlink()
        bench.run()
        assert bench.builds() != first

    def test_should_refuse_a_seed_that_turns_the_layout_off(self, bench: Bench) -> None:
        with pytest.raises(SystemExit):
            bench.run("--seed", "0")

    def test_should_run_each_benchmark_once_per_run(self, bench: Bench) -> None:
        bench.run("--benchtime", "2x")
        assert all("-test.count=1" in r for r in bench.runs())
        assert all("-test.benchtime=2x" in r for r in bench.runs())
        assert all("-test.bench=^BenchmarkX$" in r for r in bench.runs())

    def test_should_fail_on_a_regression(self, bench: Bench) -> None:
        bench.csv.write_text(WORSE)
        assert bench.run() == 1

    def test_should_only_warn_on_a_regression_when_advisory(self, bench: Bench) -> None:
        bench.csv.write_text(WORSE)
        assert bench.run("--advisory") == 0

    def test_should_write_the_flagged_benchmarks_and_pass(self, bench: Bench) -> None:
        bench.csv.write_text(WORSE)
        flagged = bench.tmp / "flagged.json"
        assert bench.run("--flagged", str(flagged)) == 0
        assert json.loads(flagged.read_text()) == {"m": ["X"]}

    def test_should_rerun_only_the_given_benchmarks(self, bench: Bench) -> None:
        only = bench.tmp / "only.json"
        only.write_text(json.dumps({"m": ["X/keys=1"]}))
        assert bench.run("--only", str(only)) == 0
        assert all("-test.bench=^BenchmarkX$/^keys=1$" in r for r in bench.runs())
        assert "Go benchmarks, rerun" in bench.summary.read_text()

    def test_should_fail_when_the_head_does_not_build(self, bench: Bench) -> None:
        (bench.module("head") / "broken").touch()
        assert bench.run() == 1
        assert all(r.startswith("base") for r in bench.runs())

    def test_should_fail_when_the_head_has_no_test_binary(self, bench: Bench) -> None:
        (bench.module("head") / "empty").touch()
        assert bench.run() == 1

    def test_should_fail_when_a_head_benchmark_fails(self, bench: Bench) -> None:
        bench.binary("head", 1)
        assert bench.run() == 1
        assert [r.split()[0] for r in bench.runs()].count("head") == 1

    def test_should_only_warn_when_the_base_does_not_build(self, bench: Bench) -> None:
        (bench.module("base") / "broken").touch()
        assert bench.run() == 0
        assert bench.stat_log.read_text().count(".txt") == 1

    def test_should_skip_a_package_with_the_same_binary(self, bench: Bench) -> None:
        (bench.module("base") / "bench.sh").write_bytes(
            (bench.module("head") / "bench.sh").read_bytes()
        )
        assert bench.run() == 0
        assert not any("-test.bench" in r for r in bench.runs())
        assert not bench.stat_log.exists()
        assert "Skipped, with the same test binary" in bench.summary.read_text()

    def test_should_fail_when_a_skipped_package_has_no_matching_benchmark(
        self, bench: Bench
    ) -> None:
        for checkout in ("base", "head"):
            bench.script(bench.module(checkout) / "bench.sh", "#!/bin/sh\n")
        assert bench.run() == 1

    def test_should_fail_when_the_head_measures_nothing(self, bench: Bench) -> None:
        bench.csv.write_text("")
        assert bench.run() == 1
