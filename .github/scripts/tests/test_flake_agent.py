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
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import pytest

import flake_agent
from flake_agent import ACTIONS, MARKER, dispatch, gate, issue_numbers, skip

REPO = "synnaxlabs/synnax"
NOW = datetime(2026, 12, 13, 12, tzinfo=UTC)
RUN_URL = "https://github.com/synnaxlabs/synnax/actions/runs/7"


def issue(
    *, state: str = "open", labels: tuple[str, ...] = ("flake",), pr: bool = False
) -> dict[str, Any]:
    out: dict[str, Any] = {
        "number": 11395,
        "title": "Flaky test: core/pkg/a_test.go: A",
        "state": state,
        "labels": [{"name": name} for name in labels],
    }
    if pr:
        out["pull_request"] = {"url": "https://api.github.com/x"}
    return out


def start(*, ago: timedelta, login: str = ACTIONS) -> dict[str, Any]:
    return {
        "event": "commented",
        "created_at": (NOW - ago).isoformat().replace("+00:00", "Z"),
        "user": {"login": login},
        "body": f"{MARKER}\nAn agent works on this: [run]({RUN_URL}).",
    }


def again(*, ago: timedelta) -> dict[str, Any]:
    return {
        "event": "commented",
        "created_at": (NOW - ago).isoformat().replace("+00:00", "Z"),
        "user": {"login": ACTIONS},
        "body": "Failed again.\n\n- Job: [Test](https://x)",
    }


def reference(number: int, *, state: str = "open", pr: bool = True) -> dict[str, Any]:
    source: dict[str, Any] = {"number": number, "state": state}
    if pr:
        source["pull_request"] = {"url": "https://api.github.com/x"}
    return {"event": "cross-referenced", "source": {"type": "issue", "issue": source}}


class Api:
    """Answers the reads of the gate and records the writes."""

    def __init__(
        self, issue: dict[str, Any], timeline: list[dict[str, Any]] | None = None
    ) -> None:
        self.issue = issue
        self.timeline = timeline or []
        self.writes: list[tuple[str, ...]] = []
        self.fail: set[str] = set()

    def read(self, path: str, *args: str) -> str:
        if path.endswith("/timeline?per_page=100"):
            return "".join(json.dumps(e) + "\n" for e in self.timeline)
        assert path == f"repos/{REPO}/issues/11395"
        return json.dumps(self.issue)

    def write(self, *args: str) -> str:
        if any(f"inputs[issue]={n}" in args for n in self.fail):
            raise subprocess.CalledProcessError(1, "gh")
        self.writes.append(args)
        return ""


def run_gate(api: Api) -> tuple[str, str]:
    return gate(api.read, api.write, REPO, 11395, run_url=RUN_URL, now=NOW)


class TestIssueNumbers:
    def test_should_list_each_issue_once(self) -> None:
        touched = [
            {"number": 11395, "key": "a", "new": True},
            {"number": 11294, "key": "b", "new": False},
            {"number": 11395, "key": "a", "new": False},
        ]
        assert issue_numbers(touched) == [11294, 11395]

    def test_should_drop_the_issues_of_a_dry_run(self) -> None:
        assert issue_numbers([{"number": 0, "key": "a", "new": True}]) == []


class TestDispatch:
    def test_should_start_the_workflow_for_each_issue_on_the_ref(self) -> None:
        api = Api(issue())
        assert dispatch(api.write, REPO, "main", [11294, 11395]) == []
        assert api.writes == [
            (
                f"repos/{REPO}/actions/workflows/agent.flake.yaml/dispatches",
                *("-X", "POST", "-f", "ref=main", "-f", f"inputs[issue]={n}"),
            )
            for n in (11294, 11395)
        ]

    def test_should_start_the_others_when_one_fails(self) -> None:
        api = Api(issue())
        api.fail = {"11294"}
        errors = dispatch(api.write, REPO, "main", [11294, 11395])
        assert [e.split(":")[0] for e in errors] == ["#11294"]
        assert len(api.writes) == 1


class TestSkip:
    def test_should_run_on_a_new_issue(self) -> None:
        assert skip(issue(), [], NOW) == ""

    def test_should_skip_a_closed_issue(self) -> None:
        assert skip(issue(state="closed"), [], NOW) == "the issue is closed"

    def test_should_skip_an_issue_without_the_flake_label(self) -> None:
        assert "no flake label" in skip(issue(labels=("bug",)), [], NOW)

    def test_should_skip_a_pull_request(self) -> None:
        assert skip(issue(pr=True), [], NOW) == "it is a pull request"

    def test_should_skip_an_issue_that_an_open_pull_request_names(self) -> None:
        timeline = [reference(11400), reference(11401, state="closed")]
        assert skip(issue(), timeline, NOW) == "open pull request #11400 names it"

    def test_should_run_when_only_closed_pull_requests_name_it(self) -> None:
        timeline = [reference(11401, state="closed"), reference(11402, pr=False)]
        assert skip(issue(), timeline, NOW) == ""

    def test_should_skip_an_issue_an_agent_started_on_in_the_last_day(self) -> None:
        timeline = [start(ago=timedelta(hours=23)), again(ago=timedelta(minutes=5))]
        assert "an agent started on it at 2026-12-12 13:00 UTC" in skip(
            issue(), timeline, NOW
        )

    def test_should_run_again_a_day_after_the_last_agent(self) -> None:
        timeline = [start(ago=timedelta(hours=25)), again(ago=timedelta(minutes=5))]
        assert skip(issue(), timeline, NOW) == ""

    def test_should_count_only_the_newest_agent(self) -> None:
        timeline = [start(ago=timedelta(hours=1)), start(ago=timedelta(hours=30))]
        assert skip(issue(), timeline, NOW) != ""

    def test_should_ignore_a_marker_that_a_person_wrote(self) -> None:
        timeline = [start(ago=timedelta(hours=1), login="someone")]
        assert skip(issue(), timeline, NOW) == ""


class TestGate:
    def test_should_comment_the_marker_and_write_the_prompt(self) -> None:
        api = Api(issue())
        verdict, prompt = run_gate(api)
        assert verdict == "run"
        assert prompt.startswith("# Flake fix\n")
        assert prompt.endswith(
            "The issue is #11395: Flaky test: core/pkg/a_test.go: A\n"
        )
        [(path, *args)] = api.writes
        assert path == f"repos/{REPO}/issues/11395/comments"
        assert f"body={MARKER}\nAn agent works on this: [run]({RUN_URL})." in args

    def test_should_neither_comment_nor_prompt_on_a_skip(self) -> None:
        api = Api(issue(), [start(ago=timedelta(hours=2))])
        verdict, prompt = run_gate(api)
        assert verdict.startswith("skip an agent started on it")
        assert prompt == ""
        assert api.writes == []

    def test_should_let_the_marker_it_wrote_stop_the_next_gate(self) -> None:
        api = Api(issue())
        run_gate(api)
        [(_, *args)] = api.writes
        body = next(a for a in args if a.startswith("body="))[len("body=") :]
        api.timeline = [
            {
                "event": "commented",
                "created_at": NOW.isoformat(),
                "user": {"login": ACTIONS},
                "body": body,
            }
        ]
        assert run_gate(api)[0].startswith("skip an agent started")


class TestMain:
    def test_should_write_the_run_and_the_prompt_to_the_output(
        self, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
    ) -> None:
        api = Api(issue())
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(
            flake_agent.gh,
            "api",
            lambda *a, retry=True: api.read(*a) if retry else api.write(*a),
        )
        out = tmp_path / "output"
        flake_agent.main(
            [
                "flake_agent.py",
                "gate",
                "11395",
                "--run-url",
                RUN_URL,
                "--output",
                str(out),
            ]
        )
        lines = out.read_text().splitlines()
        assert lines[0] == "run=true"
        delimiter = lines[1].removeprefix("prompt<<")
        assert lines[2] == "# Flake fix"
        assert lines[-1] == delimiter

    def test_should_dispatch_nothing_without_an_issues_file(
        self,
        monkeypatch: pytest.MonkeyPatch,
        tmp_path: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        api = Api(issue())
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(flake_agent.gh, "api", lambda *a, retry=True: api.write(*a))
        missing = str(tmp_path / "issues.json")
        flake_agent.main(["flake_agent.py", "dispatch", missing, "--ref", "main"])
        assert api.writes == []
        assert capsys.readouterr().out == "Issues: none\n"

    def test_should_fail_when_a_dispatch_fails(
        self, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
    ) -> None:
        api = Api(issue())
        api.fail = {"11395"}
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(flake_agent.gh, "api", lambda *a, retry=True: api.write(*a))
        path = tmp_path / "issues.json"
        path.write_text(json.dumps([{"number": 11395, "key": "a", "new": True}]))
        with pytest.raises(SystemExit, match="#11395"):
            flake_agent.main(["flake_agent.py", "dispatch", str(path), "--ref", "main"])
