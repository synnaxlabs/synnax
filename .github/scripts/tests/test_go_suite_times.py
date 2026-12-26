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
from scripts_common import write_stubs

import go_suite_times


def suite(path: str, seconds: float, passed: bool = True) -> dict[str, object]:
    return {"SuitePath": path, "RunTime": int(seconds * 1e9), "SuiteSucceeded": passed}


class TestSuiteRuns:
    def test_names_each_suite_by_its_path_from_the_root(self) -> None:
        report = [suite("/w/core/pkg/a", 2.5), suite("/w/core", 1.0)]
        assert go_suite_times.suite_runs(report, "/w/core") == {
            "./pkg/a": 2.5,
            ".": 1.0,
        }

    def test_skips_a_suite_that_failed(self) -> None:
        report = [suite("/w/core/pkg/a", 2.5, passed=False), suite("/w/core/b", 1.0)]
        assert go_suite_times.suite_runs(report, "/w/core") == {"./b": 1.0}

    def test_adds_up_the_parts_of_a_suite(self) -> None:
        report = [suite("/w/core", 2.0), suite("/w/core", 3.0)]
        assert go_suite_times.suite_runs(report, "/w/core") == {".": 5.0}

    def test_drops_a_suite_when_one_of_its_parts_failed(self) -> None:
        report = [suite("/w/core", 2.0), suite("/w/core", 3.0, passed=False)]
        assert go_suite_times.suite_runs(report, "/w/core") == {}


def spec(
    path: str, seconds: float, kind: str = "It", state: str = "passed"
) -> dict[str, object]:
    return {
        "LeafNodeType": kind,
        "State": state,
        "LeafNodeLocation": {"FileName": path, "LineNumber": 1},
        "RunTime": int(seconds * 1e9),
    }


class TestFileRuns:
    def test_adds_up_the_specs_of_each_file_of_a_named_suite(self) -> None:
        root = suite("/w/cesium", 9.0)
        root["SpecReports"] = [
            spec("/w/cesium/a_test.go", 1.0),
            spec("/w/cesium/a_test.go", 2.0),
            spec("/w/cesium/b_test.go", 4.0),
            spec("/w/cesium/internal/testutil/c.go", 0.5),
            spec("/w/cesium/a_test.go", 7.0, kind="BeforeSuite"),
        ]
        other = suite("/w/cesium/internal/x", 1.0)
        other["SpecReports"] = [spec("/w/cesium/internal/x/x_test.go", 1.0)]
        assert go_suite_times.file_runs([root, other], "/w/cesium", ["."]) == {
            ".": {"a_test.go": 3.0, "b_test.go": 4.0, "*": 0.5}
        }

    def test_skips_a_failed_suite_and_a_spec_that_did_not_pass(self) -> None:
        failed = suite("/w/cesium", 9.0, passed=False)
        failed["SpecReports"] = [spec("/w/cesium/a_test.go", 1.0)]
        assert go_suite_times.file_runs([failed], "/w/cesium", ["."]) == {".": {}}
        root = suite("/w/cesium", 9.0)
        root["SpecReports"] = [
            spec("/w/cesium/a_test.go", 1.0),
            spec("/w/cesium/a_test.go", 0.0, state="skipped"),
            spec("/w/cesium/b_test.go", 5.0, state="pending"),
        ]
        assert go_suite_times.file_runs([root], "/w/cesium", ["."]) == {
            ".": {"a_test.go": 1.0}
        }

    def test_writes_one_sorted_suite_per_key(self) -> None:
        out = go_suite_times.dump_files({".": {"b_test.go": 1.26, "a_test.go": 2.0}})
        assert json.loads(out) == {".": {"a_test.go": 2.0, "b_test.go": 1.3}}
        assert out.index("a_test.go") < out.index("b_test.go")


class TestTsv:
    def test_parses_the_lines_it_writes(self) -> None:
        times = {"./a": 1.25, "./b": 30.0}
        assert go_suite_times.parse_tsv(go_suite_times.tsv(times)) == {
            "./a": 1.2,
            "./b": 30.0,
        }

    def test_skips_blank_lines(self) -> None:
        assert go_suite_times.parse_tsv("./a\t1.0\n\n") == {"./a": 1.0}


class TestReadRun:
    def test_reads_the_build_and_run_files_of_every_shard(self, tmp_path: Path) -> None:
        for shard, name in ((1, "./a"), (2, "./b")):
            folder = tmp_path / f"suite-times-core-{shard}"
            folder.mkdir()
            (folder / f"build-{shard}.tsv").write_text(f"{name}\t{shard}0.0\n")
            (folder / f"run-{shard}.tsv").write_text(f"{name}\t{shard}.0\n")
        assert go_suite_times.read_run(tmp_path) == (
            {"./a": 10.0, "./b": 20.0},
            {"./a": 1.0, "./b": 2.0},
        )

    def test_adds_up_the_run_of_a_suite_over_its_shards(self, tmp_path: Path) -> None:
        for shard in (1, 2):
            folder = tmp_path / f"suite-times-cesium-{shard}"
            folder.mkdir()
            (folder / f"build-{shard}.tsv").write_text(".\t60.0\n")
            (folder / f"run-{shard}.tsv").write_text(f".\t{shard}00.0\n")
        assert go_suite_times.read_run(tmp_path) == ({".": 60.0}, {".": 300.0})


class TestRebuild:
    def test_takes_the_median_of_each_suite_across_runs(self) -> None:
        builds = [{"./a": 10.0}, {"./a": 30.0}, {"./a": 20.0}]
        runs = [{"./a": 1.0}, {"./a": 3.0}]
        assert go_suite_times.rebuild(builds, runs, {}) == {"./a": (20.0, 2.0)}

    def test_sorts_the_suites(self) -> None:
        times = go_suite_times.rebuild(
            [{"./b": 1.0, "./a": 1.0}], [{"./b": 1.0, "./a": 1.0}], {}
        )
        assert list(times) == ["./a", "./b"]

    def test_keeps_the_old_time_of_a_suite_with_no_record_of_it(self) -> None:
        old = {"./a": (5.0, 6.0), "./b": (7.0, 8.0)}
        times = go_suite_times.rebuild([{"./a": 1.0}], [{"./b": 2.0}], old)
        assert times == {"./a": (1.0, 6.0), "./b": (7.0, 2.0)}

    def test_drops_a_suite_that_no_run_recorded(self) -> None:
        old = {"./gone": (5.0, 6.0)}
        assert go_suite_times.rebuild([{"./a": 1.0}], [{"./a": 2.0}], old) == {
            "./a": (1.0, 2.0)
        }

    def test_drops_a_new_suite_with_only_one_of_the_two_times(self) -> None:
        assert go_suite_times.rebuild([{"./a": 1.0}], [{"./b": 2.0}], {}) == {}


class TestDump:
    def test_writes_the_format_of_the_core_file(self) -> None:
        path = go_suite_times.TIMES / "core.json"
        assert go_suite_times.dump(go_suite_times.load(path)) == path.read_text()

    def test_rounds_to_a_tenth_of_a_second(self) -> None:
        text = go_suite_times.dump({"./a": (1.26, 2.0)})
        assert text == '{\n  "./a": [1.3, 2.0]\n}\n'
        assert json.loads(text) == {"./a": [1.3, 2.0]}


def fake_download(tmp_path: Path, code: int, output: str) -> Path:
    """Writes a download_run_artifacts.sh that prints output and exits with code."""
    script = f"#!/bin/sh\necho '{output}'\nexit {code}\n"
    return write_stubs(tmp_path, {"download_run_artifacts.sh": script})


class TestDownload:
    def test_returns_true_when_the_run_has_artifacts(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(go_suite_times, "SCRIPTS", fake_download(tmp_path, 0, "ok"))
        assert go_suite_times.download(1, "p", tmp_path / "out")

    def test_prints_the_reason_of_a_failed_download(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        scripts = fake_download(tmp_path, 1, "::error::HTTP 403")
        monkeypatch.setattr(go_suite_times, "SCRIPTS", scripts)
        assert not go_suite_times.download(7, "p", tmp_path / "out")
        assert capsys.readouterr().err == "Run 7: ::error::HTTP 403\n"

    @pytest.mark.parametrize(
        "output",
        [
            "no artifact matches any of the names or patterns provided",
            "no valid artifacts found to download",
        ],
    )
    def test_prints_nothing_for_a_run_with_no_artifacts(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
        output: str,
    ) -> None:
        scripts = fake_download(tmp_path, 1, output)
        monkeypatch.setattr(go_suite_times, "SCRIPTS", scripts)
        assert not go_suite_times.download(7, "p", tmp_path / "out")
        assert capsys.readouterr().err == ""


class FakeArtifacts:
    """Serves the artifacts of each run, and has none for the runs it does not hold."""

    def __init__(self, runs: dict[int, dict[str, str]]) -> None:
        self.runs = runs
        self.patterns: list[str] = []
        self.downloaded: list[int] = []

    def list(self, limit: int) -> list[int]:
        return list(self.runs)[:limit]

    def download(self, run: int, pattern: str, folder: Path) -> bool:
        self.patterns.append(pattern)
        self.downloaded.append(run)
        files = self.runs[run]
        if not files:
            return False
        artifact = folder / "suite-times-core-1"
        artifact.mkdir(parents=True)
        for name, text in files.items():
            (artifact / name).write_text(text)
        return True


class TestMain:
    def test_record_prints_the_run_time_of_each_suite(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        report = tmp_path / "ginkgo.json"
        report.write_text(json.dumps([suite(str(tmp_path / "pkg" / "a"), 1.5)]))
        args = ["record", str(report), f"--root={tmp_path}"]
        assert go_suite_times.main(args) == 0
        assert capsys.readouterr().out == "./pkg/a\t1.5\n"

    def test_rebuild_writes_the_medians_of_the_runs_with_artifacts(
        self, tmp_path: Path
    ) -> None:
        out = tmp_path / "core.json"
        out.write_text('{\n  "./old": [1.0, 1.0]\n}\n')
        fake = FakeArtifacts(
            {
                1: {"build-1.tsv": "./a\t10.0\n", "run-1.tsv": "./a\t1.0\n"},
                2: {},
                3: {"build-1.tsv": "./a\t20.0\n", "run-1.tsv": "./a\t2.0\n"},
            }
        )
        args = ["rebuild", "--runs=3", f"--out={out}"]
        assert go_suite_times.main(args, fake.list, fake.download) == 0
        assert out.read_text() == '{\n  "./a": [15.0, 1.5]\n}\n'
        assert fake.patterns == ["suite-times-core-*"] * 3

    def test_rebuild_writes_the_file_medians_beside_the_times(
        self, tmp_path: Path
    ) -> None:
        out = tmp_path / "cesium.json"
        fake = FakeArtifacts(
            {
                1: {
                    "build-1.tsv": ".\t10.0\n",
                    "run-1.tsv": ".\t4.0\n",
                    "files-1.tsv": ".\ta_test.go\t4.0\n",
                },
                2: {
                    "build-1.tsv": ".\t10.0\n",
                    "run-1.tsv": ".\t2.0\n",
                    "files-1.tsv": ".\ta_test.go\t2.0\n",
                },
            }
        )
        args = ["rebuild", "--module=cesium", "--runs=2", f"--out={out}"]
        assert go_suite_times.main(args, fake.list, fake.download) == 0
        files = json.loads((tmp_path / "cesium.files.json").read_text())
        assert files == {".": {"a_test.go": 3.0}}

    def test_rebuild_writes_no_files_file_when_no_run_recorded_one(
        self, tmp_path: Path
    ) -> None:
        out = tmp_path / "core.json"
        fake = FakeArtifacts(
            {1: {"build-1.tsv": "./a\t10.0\n", "run-1.tsv": "./a\t1.0\n"}}
        )
        args = ["rebuild", "--runs=1", f"--out={out}"]
        assert go_suite_times.main(args, fake.list, fake.download) == 0
        assert not (tmp_path / "core.files.json").exists()

    def test_rebuild_reads_older_runs_until_enough_hold_the_times(
        self, tmp_path: Path
    ) -> None:
        out = tmp_path / "core.json"
        files = {"build-1.tsv": "./a\t10.0\n", "run-1.tsv": "./a\t1.0\n"}
        fake = FakeArtifacts({1: {}, 2: {}, 3: files, 4: files, 5: files})
        args = ["rebuild", "--runs=2", f"--out={out}"]
        assert go_suite_times.main(args, fake.list, fake.download) == 0
        assert fake.downloaded == [1, 2, 3, 4]

    def test_rebuild_fails_and_keeps_the_file_when_no_run_has_times(
        self, tmp_path: Path
    ) -> None:
        out = tmp_path / "core.json"
        out.write_text("{}\n")
        fake = FakeArtifacts({1: {}})
        args = ["rebuild", f"--out={out}"]
        assert go_suite_times.main(args, fake.list, fake.download) == 1
        assert out.read_text() == "{}\n"


class TestReadFiles:
    def test_adds_up_the_parts_of_a_suite_over_the_shards(self, tmp_path: Path) -> None:
        for shard, text in (
            (1, ".\ta_test.go\t3.0\n"),
            (2, ".\ta_test.go\t1.0\n.\t*\t2.0\n"),
        ):
            folder = tmp_path / f"suite-times-cesium-{shard}"
            folder.mkdir()
            (folder / f"files-{shard}.tsv").write_text(text)
        assert go_suite_times.read_files(tmp_path) == {
            ".": {"a_test.go": 4.0, "*": 2.0}
        }

    def test_reads_the_lines_that_record_writes(self, tmp_path: Path) -> None:
        files = {".": {"a_test.go": 1.25, "b_test.go": 2.0}}
        (tmp_path / "files-1.tsv").write_text(go_suite_times.file_tsv(files))
        assert go_suite_times.read_files(tmp_path) == {
            ".": {"a_test.go": 1.2, "b_test.go": 2.0}
        }


class TestFileMedians:
    def test_takes_the_median_of_each_file_over_the_runs(self) -> None:
        runs = [{".": {"a_test.go": 1.0}}, {".": {"a_test.go": 3.0, "b_test.go": 2.0}}]
        assert go_suite_times.file_medians(runs) == {
            ".": {"a_test.go": 2.0, "b_test.go": 2.0}
        }


class TestRecordFiles:
    def test_writes_the_file_times_of_the_split_suites(self, tmp_path: Path) -> None:
        root = suite(str(tmp_path), 4.0)
        root["SpecReports"] = [spec(str(tmp_path / "a_test.go"), 4.0)]
        other = suite(str(tmp_path / "x"), 1.0)
        other["SpecReports"] = [spec(str(tmp_path / "x" / "x_test.go"), 1.0)]
        report = tmp_path / "ginkgo-1.json"
        report.write_text(json.dumps([root, other]))
        split = tmp_path / "split.json"
        split.write_text(json.dumps({".": {"a_test.go": 1.0}}))
        out = tmp_path / "files-1.tsv"
        args = ["record", str(report), "--root", str(tmp_path)]
        args += ["--split", str(split), "--files-out", str(out)]
        assert go_suite_times.main(args) == 0
        assert out.read_text() == ".\ta_test.go\t4.0\n"

    def test_writes_no_file_times_without_a_files_file(self, tmp_path: Path) -> None:
        report = tmp_path / "ginkgo-1.json"
        report.write_text(json.dumps([suite(str(tmp_path), 4.0)]))
        out = tmp_path / "files-1.tsv"
        args = ["record", str(report), "--root", str(tmp_path)]
        args += ["--split", str(tmp_path / "none.json"), "--files-out", str(out)]
        assert go_suite_times.main(args) == 0
        assert not out.exists()
