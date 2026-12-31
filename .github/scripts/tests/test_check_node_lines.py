#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
import urllib.request
from datetime import date
from pathlib import Path

import pytest

import check_node_lines
from check_node_lines import (
    PUBLISHED,
    ROOT,
    Schedule,
    allows,
    check,
    ci_lines,
    main,
)

ENGINES = "^22.20.0 || ^24.5.0 || >=26"
TODAY = date(2026, 12, 13)
SCHEDULE: Schedule = {
    "v0.12": {"start": "2015-02-06", "end": "2016-12-31"},
    "v20": {"lts": "2023-10-24", "end": "2026-04-30"},
    "v22": {"lts": "2024-10-29", "end": "2027-04-30"},
    "v24": {"lts": "2025-10-28", "end": "2028-04-30"},
    "v25": {"start": "2025-10-15", "end": "2026-06-01"},
    "v26": {"lts": "2026-10-28", "end": "2029-04-30"},
    "v27": {"lts": "2027-10-20", "end": "2030-04-30"},
}
WORKFLOW = """
        node: ${{ fromJSON(inputs.node_lts && '["", "22.22.2", "24"]' || '[""]') }}
"""


class TestAllows:
    @pytest.mark.parametrize(
        ("line", "allowed"), [(20, False), (22, True), (23, False), (24, True)]
    )
    def test_should_match_caret_ranges_by_line(self, line: int, allowed: bool) -> None:
        assert allows(ENGINES, line) is allowed

    def test_should_allow_each_line_from_an_open_floor(self) -> None:
        assert allows(ENGINES, 26)
        assert allows(ENGINES, 31)
        assert not allows(">=26", 25)

    def test_should_allow_the_line_of_a_bound_that_is_not_whole(self) -> None:
        assert allows("<24.1.0", 24)
        assert not allows("<24.0.0", 24)
        assert allows(">22.1", 22)
        assert not allows(">22", 22)

    def test_should_need_every_comparator_of_a_group(self) -> None:
        assert allows(">=22 <25", 24)
        assert not allows(">=22 <25", 25)

    def test_should_reject_a_range_it_cannot_read(self) -> None:
        with pytest.raises(ValueError, match="not a range this check reads"):
            allows("22.x", 22)


class TestCiLines:
    def test_should_read_the_matrix_and_dev_engines(self) -> None:
        assert ci_lines(WORKFLOW, "26.14.0") == {22, 24, 26}

    def test_should_fail_when_the_matrix_moves(self) -> None:
        with pytest.raises(ValueError, match=r"lists no Node\.js LTS versions"):
            ci_lines("node: [22]", "26.14.0")

    def test_should_read_the_repository_workflow(self) -> None:
        workflow = (ROOT / ".github" / "workflows" / "test.ts.yaml").read_text()
        assert 22 in ci_lines(workflow, "26.14.0")


class TestCheck:
    def test_should_pass_supported_and_ci_lines(self) -> None:
        engines = {"x/ts": ENGINES}
        assert check(SCHEDULE, engines, {22, 24, 26}, TODAY) == []

    def test_should_fail_an_allowed_line_past_its_end_of_life(self) -> None:
        engines = {"x/ts": ENGINES, "client/ts": "^24.5.0 || >=26"}
        problems = check(SCHEDULE, engines, {22, 24, 26}, date(2027, 5, 1))
        assert len(problems) == 1
        assert "x/ts allows Node.js 22" in problems[0]

    def test_should_ignore_a_line_with_no_lts(self) -> None:
        assert check(SCHEDULE, {"x/ts": ">=20"}, {22, 24, 26}, date(2026, 6, 2)) == [
            "x/ts allows Node.js 20 ('>=20'), which reached its end of life on "
            "2026-04-30. Raise the engines floor."
        ]

    def test_should_fail_an_lts_line_that_ci_does_not_test(self) -> None:
        problems = check(SCHEDULE, {"x/ts": ENGINES}, {22, 24}, TODAY)
        assert len(problems) == 1
        assert "Node.js 26 is an LTS line" in problems[0]

    def test_should_not_need_a_line_before_its_lts_date(self) -> None:
        assert check(SCHEDULE, {"x/ts": ENGINES}, {22, 24}, date(2026, 10, 27)) == []


class TestMain:
    def write(self, root: Path, engines: str) -> None:
        for package in PUBLISHED:
            (root / package).mkdir(parents=True)
            manifest = {"engines": {"node": engines}}
            (root / package / "package.json").write_text(json.dumps(manifest))
        dev = {"devEngines": {"runtime": {"version": "26.14.0"}}}
        (root / "package.json").write_text(json.dumps(dev))
        (root / ".github" / "workflows").mkdir(parents=True)
        (root / ".github" / "workflows" / "test.ts.yaml").write_text(WORKFLOW)

    def test_should_pass_the_current_lines(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self.write(tmp_path, ENGINES)
        assert main(tmp_path, lambda: SCHEDULE, TODAY) == 0
        assert "CI tests [22, 24, 26]" in capsys.readouterr().out

    def test_should_fail_with_an_error_annotation(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self.write(tmp_path, ENGINES)
        assert main(tmp_path, lambda: SCHEDULE, date(2027, 5, 1)) == 1
        assert capsys.readouterr().err.count("::error::") == len(PUBLISHED)

    def test_should_read_the_schedule_of_node(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        self.write(tmp_path, ENGINES)
        answers = {check_node_lines.SCHEDULE: json.dumps(SCHEDULE).encode()}
        monkeypatch.setattr(
            urllib.request, "urlopen", lambda url, timeout: io.BytesIO(answers[url])
        )
        assert main(tmp_path, today=TODAY) == 0
