#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
import sys
from typing import Any

import pytest

import gh
import recheck_rules
from recheck_rules import JOB, recheck

REPO = "synnaxlabs/synnax"


def job(id: int, *, conclusion: str | None, status: str = "completed") -> Any:
    return {"id": id, "name": JOB, "status": status, "conclusion": conclusion}


class Fake:
    """Answers the reads of recheck and records its writes."""

    def __init__(
        self, children: list[dict[str, Any]], runs: dict[str, list[list[Any]]]
    ) -> None:
        self.children = children
        self.runs = runs
        """The rules jobs of each run, newest run first, for each head sha."""
        self.writes: list[str] = []
        self.fail: set[str] = set()
        """The rerun paths that fail."""

    def api(self, path: str, *args: str) -> str:
        if path == f"repos/{REPO}/pulls/3":
            return "sy-1-parent\n"
        if path.startswith(f"repos/{REPO}/pulls?"):
            assert "base=sy-1-parent" in path
            return json.dumps(self.children)
        if "/runs?" in path:
            sha = path.split("head_sha=")[1].split("&")[0]
            return json.dumps(
                [f"{sha}-{i}" for i in range(len(self.runs.get(sha, [])))]
            )
        run = path.split("/runs/")[1].split("/")[0]
        sha, i = run.rsplit("-", 1)
        return json.dumps(self.runs[sha][int(i)])

    def write(self, path: str, *args: str) -> str:
        assert args == ("-X", "POST")
        if path in self.fail:
            raise subprocess.CalledProcessError(1, ["gh", "api", path])
        self.writes.append(path)
        return ""


class TestRecheck:
    """Tests the rerun of the rules check of each child of a parent."""

    def test_reruns_the_newest_rules_job_that_ran(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}],
            {"a": [[job(7, conclusion="skipped")], [job(6, conclusion="failure")]]},
        )
        assert recheck(fake.api, fake.write, REPO, 3) == ([12], [])
        assert fake.writes == [f"repos/{REPO}/actions/jobs/6/rerun"]

    def test_reruns_each_child(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}, {"number": 13, "sha": "b"}],
            {
                "a": [[job(6, conclusion="failure")]],
                "b": [[job(8, conclusion="success")]],
            },
        )
        assert recheck(fake.api, fake.write, REPO, 3) == ([12, 13], [])
        assert len(fake.writes) == 2

    def test_skips_a_running_job(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}],
            {"a": [[job(6, conclusion=None, status="in_progress")]]},
        )
        assert recheck(fake.api, fake.write, REPO, 3) == ([], [])
        assert fake.writes == []

    def test_skips_a_child_without_a_rules_job(self) -> None:
        fake = Fake([{"number": 12, "sha": "a"}], {})
        assert recheck(fake.api, fake.write, REPO, 3) == ([], [])

    def test_does_nothing_without_children(self) -> None:
        fake = Fake([], {})
        assert recheck(fake.api, fake.write, REPO, 3) == ([], [])

    def test_goes_on_after_a_failed_rerun(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}, {"number": 13, "sha": "b"}],
            {
                "a": [[job(6, conclusion="failure")]],
                "b": [[job(8, conclusion="success")]],
            },
        )
        fake.fail.add(f"repos/{REPO}/actions/jobs/6/rerun")
        assert recheck(fake.api, fake.write, REPO, 3) == ([13], [12])
        assert fake.writes == [f"repos/{REPO}/actions/jobs/8/rerun"]


class TestMain:
    """Tests the writes and the exit status of the command."""

    def run(self, monkeypatch: pytest.MonkeyPatch, fake: Fake) -> None:
        def api(*args: str, retry: bool = True) -> str:
            return fake.api(*args) if retry else fake.write(*args)

        monkeypatch.setattr(gh, "api", api)
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(sys, "argv", ["recheck_rules.py", "3"])
        recheck_rules.main()

    def test_reruns_without_a_retry(self, monkeypatch: pytest.MonkeyPatch) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        self.run(monkeypatch, fake)
        assert fake.writes == [f"repos/{REPO}/actions/jobs/6/rerun"]

    def test_exits_1_after_a_failed_rerun(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        fake.fail.add(f"repos/{REPO}/actions/jobs/6/rerun")
        with pytest.raises(SystemExit) as exit:
            self.run(monkeypatch, fake)
        assert exit.value.code == 1
