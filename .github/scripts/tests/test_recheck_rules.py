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
from collections.abc import Callable
from typing import Any

import pytest

import gh
import recheck_rules
from recheck_rules import JOB, POLLS, recheck

REPO = "synnaxlabs/synnax"
ACTIVE = "gh: The workflow run containing this job is already running (HTTP 403)\n"
FORBIDDEN = "gh: Resource not accessible by integration (HTTP 403)\n"


def job(id: int, *, conclusion: str | None, status: str = "completed") -> Any:
    return {"id": id, "name": JOB, "status": status, "conclusion": conclusion}


class Fake:
    """Answers the reads of recheck and records its writes."""

    def __init__(
        self, children: list[dict[str, Any]], runs: dict[str, list[list[Any]]]
    ) -> None:
        self.children = children
        self.runs = runs
        """The rules jobs of each run, newest run first, for each head sha. The API
        lists the runs oldest first."""
        self.writes: list[str] = []
        self.fail: dict[str, str] = {}
        """The stderr of each rerun path that fails."""
        self.waits: list[Callable[[], None]] = []
        """What changes on GitHub during each wait, in order."""
        self.slept = 0

    def sleep(self, seconds: float) -> None:
        self.slept += 1
        if self.waits:
            self.waits.pop(0)()

    def api(self, path: str, *args: str) -> str:
        if path == f"repos/{REPO}/pulls/3":
            return "sy-1-parent\n"
        if path.startswith(f"repos/{REPO}/pulls?"):
            assert "base=sy-1-parent" in path
            return json.dumps(self.children)
        if "/runs?" in path:
            sha = path.split("head_sha=")[1].split("&")[0]
            count = len(self.runs.get(sha, []))
            return json.dumps([f"{sha}-{i}" for i in range(count)])
        run = path.split("/runs/")[1].split("/")[0]
        sha, i = run.rsplit("-", 1)
        return json.dumps(self.runs[sha][-1 - int(i)])

    def write(self, path: str, *args: str) -> str:
        assert args == ("-X", "POST")
        if path in self.fail:
            raise subprocess.CalledProcessError(
                1, ["gh", "api", path], stderr=self.fail[path]
            )
        self.writes.append(path)
        return ""


class TestRecheck:
    """Tests the rerun of the rules check of each child of a parent."""

    def test_reruns_the_newest_rules_job_that_ran(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}],
            {"a": [[job(7, conclusion="skipped")], [job(6, conclusion="failure")]]},
        )
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([12], [])
        assert fake.writes == [f"repos/{REPO}/actions/jobs/6/rerun"]

    def test_reruns_the_job_of_the_newest_run(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}],
            {"a": [[job(7, conclusion="success")], [job(6, conclusion="cancelled")]]},
        )
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([12], [])
        assert fake.writes == [f"repos/{REPO}/actions/jobs/7/rerun"]

    def test_reruns_each_child(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}, {"number": 13, "sha": "b"}],
            {
                "a": [[job(6, conclusion="failure")]],
                "b": [[job(8, conclusion="success")]],
            },
        )
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([12, 13], [])
        assert len(fake.writes) == 2

    def test_skips_a_queued_job(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}],
            {"a": [[job(6, conclusion=None, status="queued")]]},
        )
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([], [])
        assert (fake.writes, fake.slept) == ([], 0)

    def test_reruns_a_running_job_after_it_ends(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}],
            {"a": [[job(6, conclusion=None, status="in_progress")]]},
        )
        fake.waits.append(lambda: fake.runs.update(a=[[job(6, conclusion="success")]]))
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([12], [])
        assert fake.writes == [f"repos/{REPO}/actions/jobs/6/rerun"]
        assert fake.slept == 1

    def test_reruns_a_completed_job_after_its_run_ends(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = ACTIVE
        fake.waits.append(fake.fail.clear)
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([12], [])
        assert fake.writes == [f"repos/{REPO}/actions/jobs/6/rerun"]
        assert fake.slept == 1

    def test_leaves_the_old_head_after_a_push_during_the_wait(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}],
            {
                "a": [[job(6, conclusion="failure")]],
                "b": [[job(9, conclusion=None, status="queued")]],
            },
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = ACTIVE

        def push() -> None:
            fake.fail.clear()
            fake.children = [{"number": 12, "sha": "b"}]

        fake.waits.append(push)
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([], [])
        assert fake.writes == []

    def test_leaves_a_child_that_gets_a_new_base_during_the_wait(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = ACTIVE
        fake.waits.append(fake.children.clear)
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([], [])

    def test_fails_when_the_run_does_not_end(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = ACTIVE
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([], [12])
        assert fake.slept == POLLS

    def test_does_not_wait_after_another_403(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = FORBIDDEN
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([], [12])
        assert fake.slept == 0

    def test_skips_a_child_without_a_rules_job(self) -> None:
        fake = Fake([{"number": 12, "sha": "a"}], {})
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([], [])

    def test_does_nothing_without_children(self) -> None:
        fake = Fake([], {})
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([], [])

    def test_goes_on_after_a_failed_rerun(self) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}, {"number": 13, "sha": "b"}],
            {
                "a": [[job(6, conclusion="failure")]],
                "b": [[job(8, conclusion="success")]],
            },
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = FORBIDDEN
        assert recheck(fake.api, fake.write, REPO, 3, fake.sleep) == ([13], [12])
        assert fake.writes == [f"repos/{REPO}/actions/jobs/8/rerun"]


class TestMain:
    """Tests the writes and the exit status of the command."""

    def run(self, monkeypatch: pytest.MonkeyPatch, fake: Fake) -> None:
        def run(args: list[str], **kwargs: Any) -> subprocess.CompletedProcess[str]:
            assert args[:2] == ["gh", "api"]
            try:
                out = fake.write(*args[2:])
            except subprocess.CalledProcessError as e:
                return subprocess.CompletedProcess(args, 1, "", e.stderr)
            return subprocess.CompletedProcess(args, 0, out, "")

        monkeypatch.setattr(gh, "api", fake.api)
        monkeypatch.setattr(subprocess, "run", run)
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(sys, "argv", ["recheck_rules.py", "3"])
        recheck_rules.main()

    def test_reruns_without_a_retry(self, monkeypatch: pytest.MonkeyPatch) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        self.run(monkeypatch, fake)
        assert fake.writes == [f"repos/{REPO}/actions/jobs/6/rerun"]

    def test_waits_when_github_says_that_the_run_is_active(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = ACTIVE
        fake.waits.append(fake.fail.clear)
        monkeypatch.setattr(recheck_rules.recheck, "__defaults__", (fake.sleep,))
        self.run(monkeypatch, fake)
        assert fake.writes == [f"repos/{REPO}/actions/jobs/6/rerun"]
        assert ACTIVE in capsys.readouterr().err

    def test_exits_1_after_a_failed_rerun(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        fake = Fake(
            [{"number": 12, "sha": "a"}], {"a": [[job(6, conclusion="failure")]]}
        )
        fake.fail[f"repos/{REPO}/actions/jobs/6/rerun"] = FORBIDDEN
        with pytest.raises(SystemExit) as exit:
            self.run(monkeypatch, fake)
        assert exit.value.code == 1
