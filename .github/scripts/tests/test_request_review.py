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
from pathlib import Path
from typing import Any

import pytest
import yaml

import gh
import request_review
from request_review import (
    GATE,
    HUMAN,
    MERGEABLE_READS,
    MERGEABLE_WAIT,
    blockers,
    engaged,
    request,
    waiting,
)

REPO = "synnaxlabs/synnax"
SHA = "abc"
REVIEWERS = f"repos/{REPO}/pulls/5/requested_reviewers"


def pull(**fields: Any) -> dict[str, Any]:
    """A ready review/human pull request that a bot opened."""
    base: dict[str, Any] = {
        "state": "OPEN",
        "isDraft": False,
        "mergeable": "MERGEABLE",
        "headRefOid": SHA,
        "baseRefName": "main",
        "author": {"__typename": "Bot"},
        "labels": {"nodes": [{"name": HUMAN}]},
        "reviewThreads": {"nodes": [{"isResolved": True}]},
        "latestOpinionatedReviews": {"nodes": []},
    }
    return {**base, **fields}


class Fake:
    """Serves pull request 5 through the gh API calls the script makes, and records its
    writes."""

    def __init__(self) -> None:
        self.pulls = [pull()]
        self.required = [GATE, "OK", "CodeQL gate"]
        self.runs: dict[str, list[dict[str, Any]]] = {
            "OK": [run("success")],
            "CodeQL gate": [run("success")],
        }
        self.statuses: list[dict[str, str]] = []
        self.timeline: list[dict[str, Any]] = []
        self.writes: list[tuple[str, ...]] = []
        self.reads: list[str] = []
        self.sleeps: list[float] = []

    def api(self, *args: str) -> str:
        jq = args[args.index("--jq") + 1] if "--jq" in args else "."
        if args[0] == "graphql":
            body: Any = {"data": {"repository": {"pullRequest": self.pulls.pop(0)}}}
        elif args[0] == "--paginate":
            self.reads.append(args[1])
            assert args[1] == f"repos/{REPO}/issues/5/timeline?per_page=100"
            body = self.timeline
        elif args[0].startswith(f"repos/{REPO}/rules/branches/main?"):
            rule = {"type": "required_status_checks", "parameters": {}}
            rule["parameters"] = {
                "required_status_checks": [{"context": c} for c in self.required]
            }
            body = [{"type": "pull_request"}, rule]
        elif "/check-runs?" in args[0]:
            assert f"/commits/{SHA}/" in args[0]
            name = args[0].split("check_name=")[1].split("&")[0].replace("%20", " ")
            body = {"check_runs": self.runs.get(name, [])}
        elif args[0] == f"repos/{REPO}/commits/{SHA}/status?per_page=100":
            body = {"statuses": self.statuses}
        else:
            raise AssertionError(f"unexpected read {args}")
        return subprocess.run(
            ["jq", "-c", jq],
            input=json.dumps(body),
            capture_output=True,
            text=True,
            check=True,
        ).stdout

    def write(self, *args: str) -> str:
        self.writes.append(args)
        return ""

    def request(self) -> str:
        return request(
            self.api,
            self.write,
            REPO,
            number=5,
            sha=SHA,
            reviewer="someone",
            sleep=self.sleeps.append,
        )


def run(conclusion: str | None, *, started: str = "2026-12-16T10:00:00Z") -> Any:
    status = "completed" if conclusion else "in_progress"
    return {"status": status, "conclusion": conclusion, "started_at": started}


@pytest.fixture
def fake() -> Fake:
    return Fake()


class TestRequest:
    """Tests the review request for a bot pull request once it is ready."""

    def test_requests_the_reviewer_when_the_pull_request_is_ready(
        self, fake: Fake
    ) -> None:
        assert fake.request() == "requested someone"
        assert fake.writes == [(REVIEWERS, "-X", "POST", "-f", "reviewers[]=someone")]

    def test_waits_while_ci_runs(self, fake: Fake) -> None:
        """Should not ask for a review of a pull request whose CI has not passed."""
        fake.runs["OK"] = [run(None)]
        assert fake.request() == "not ready: OK in_progress"
        assert fake.writes == []

    def test_waits_while_ci_fails(self, fake: Fake) -> None:
        fake.runs["OK"] = [run("failure")]
        assert "OK failure" in fake.request()
        assert fake.writes == []

    def test_takes_the_newest_run_of_a_check(self, fake: Fake) -> None:
        fake.runs["OK"] = [
            run("failure", started="2026-12-16T09:00:00Z"),
            run("success", started="2026-12-16T10:00:00Z"),
        ]
        assert fake.request() == "requested someone"

    def test_waits_for_a_required_check_that_has_not_reported(self, fake: Fake) -> None:
        del fake.runs["CodeQL gate"]
        assert fake.request() == "not ready: CodeQL gate missing"

    def test_reads_a_required_commit_status(self, fake: Fake) -> None:
        fake.required.append("license/cla")
        fake.statuses = [{"context": "license/cla", "state": "pending"}]
        assert fake.request() == "not ready: license/cla pending"

    def test_leaves_the_review_gate_to_the_job_that_runs_this(self, fake: Fake) -> None:
        """Should not read the Review gate status, which the gate job posts after it
        judged the head."""
        assert fake.request() == "requested someone"
        assert GATE not in fake.runs

    def test_reads_mergeable_again_when_github_has_not_computed_it(
        self, fake: Fake
    ) -> None:
        """Should wait between reads, since GitHub computes mergeable in the
        background."""
        fake.pulls = [pull(mergeable="UNKNOWN"), pull(mergeable="UNKNOWN"), pull()]
        assert fake.request() == "requested someone"
        assert fake.sleeps == [MERGEABLE_WAIT, MERGEABLE_WAIT]

    def test_stops_reading_mergeable_after_a_bound(self, fake: Fake) -> None:
        fake.pulls = [pull(mergeable="UNKNOWN")] * MERGEABLE_READS
        assert fake.request() == "not ready: mergeable unknown"
        assert len(fake.sleeps) == MERGEABLE_READS - 1

    @pytest.mark.parametrize(
        "event",
        [
            {"event": "review_requested", "user": {"type": "Bot"}},
            {"event": "reviewed", "user": {"type": "User"}},
        ],
    )
    def test_asks_no_reviewer_once_anyone_was_asked_or_reviewed(
        self, fake: Fake, event: dict[str, Any]
    ) -> None:
        """Should leave a pull request alone after a request, even one a person
        removed or handed to someone else, so a push asks nobody again."""
        fake.timeline = [event]
        assert fake.request() == "unchanged: a reviewer was asked or reviewed"
        assert fake.writes == []

    def test_requests_the_reviewer_after_a_bot_review(self, fake: Fake) -> None:
        """Should not count a review that Sedosaur posted."""
        fake.timeline = [
            {"event": "commented", "user": {"type": "User"}},
            {"event": "reviewed", "user": {"type": "Bot"}},
        ]
        assert fake.request() == "requested someone"

    def test_skips_a_head_the_gate_did_not_judge(self, fake: Fake) -> None:
        fake.pulls = [pull(headRefOid="def")]
        assert fake.request() == "unchanged: the head moved"
        assert fake.writes == []

    def test_reads_the_timeline_only_when_ready(self, fake: Fake) -> None:
        fake.runs["OK"] = [run(None)]
        fake.request()
        assert fake.reads == []


class TestBlockers:
    """Tests the rules of a ready pull request that the Review gate does not hold."""

    def test_passes_a_ready_pull_request(self) -> None:
        assert blockers(pull(), sha=SHA, checks={"OK": "success"}) == []

    @pytest.mark.parametrize("state", ["skipped", "neutral"])
    def test_accepts_a_check_github_accepts(self, state: str) -> None:
        assert blockers(pull(), sha=SHA, checks={"OK": state}) == []

    @pytest.mark.parametrize(
        ("fields", "blocker"),
        [
            ({"isDraft": True}, "draft"),
            ({"mergeable": "CONFLICTING"}, "conflicts"),
            ({"mergeable": "UNKNOWN"}, "mergeable unknown"),
            ({"author": {"__typename": "User"}}, "a person opened it"),
            ({"author": None}, "a person opened it"),
            ({"labels": {"nodes": [{"name": "review/bot"}]}}, f"not {HUMAN}"),
            (
                {"reviewThreads": {"nodes": [{"isResolved": False}] * 2}},
                "2 open threads",
            ),
            (
                {
                    "latestOpinionatedReviews": {
                        "nodes": [
                            {
                                "state": "CHANGES_REQUESTED",
                                "author": {"__typename": "User"},
                            }
                        ]
                    }
                },
                "changes requested",
            ),
        ],
    )
    def test_names_each_failed_rule(self, fields: dict[str, Any], blocker: str) -> None:
        assert blockers(pull(**fields), sha=SHA, checks={}) == [blocker]

    def test_ignores_a_bot_request_for_changes(self) -> None:
        reviews = {
            "nodes": [{"state": "CHANGES_REQUESTED", "author": {"__typename": "Bot"}}]
        }
        assert (
            blockers(pull(latestOpinionatedReviews=reviews), sha=SHA, checks={}) == []
        )

    def test_names_only_the_state_of_a_closed_pull_request(self) -> None:
        assert blockers(pull(state="MERGED", isDraft=True), sha=SHA, checks={}) == [
            "merged"
        ]


def listed(number: int, **fields: Any) -> dict[str, Any]:
    """A pull request as Relay - Sweep lists it: a Dependabot review/human one that
    asks no reviewer."""
    base: dict[str, Any] = {
        "number": number,
        "isCrossRepository": False,
        "author": "dependabot[bot]",
        "labels": [HUMAN],
        "requested": 0,
    }
    return {**base, **fields}


class TestWaiting:
    """Tests the choice of the Dependabot pull requests that Relay - Sweep sends to
    Check - Review, since CI of Dependabot cannot."""

    def timelines(self, events: dict[int, list[dict[str, Any]]]) -> Callable[..., str]:
        def api(*args: str) -> str:
            assert args[0] == "--paginate"
            number = int(args[1].split("/issues/")[1].split("/")[0])
            assert args[1].endswith("/timeline?per_page=100")
            jq = args[args.index("--jq") + 1]
            return subprocess.run(
                ["jq", "-c", jq],
                input=json.dumps(events.get(number, [])),
                capture_output=True,
                text=True,
                check=True,
            ).stdout

        return api

    def test_sends_a_pull_request_that_waits_for_its_first_request(self) -> None:
        assert waiting(self.timelines({}), REPO, [listed(7)]) == [7]

    def test_counts_a_bot_review_as_no_review(self) -> None:
        events = {7: [{"event": "reviewed", "user": {"type": "Bot"}}]}
        assert waiting(self.timelines(events), REPO, [listed(7)]) == [7]

    @pytest.mark.parametrize(
        "fields",
        [
            {"requested": 1},
            {"author": "synnax-claude-code[bot]"},
            {"author": "someone"},
            {"labels": ["review/bot"]},
            {"isCrossRepository": True},
        ],
    )
    def test_skips_a_pull_request_that_needs_no_sweep(
        self, fields: dict[str, Any]
    ) -> None:
        """Should leave an agent's pull request to the dispatch of its own CI."""
        assert waiting(self.timelines({}), REPO, [listed(7, **fields)]) == []

    @pytest.mark.parametrize(
        "event",
        [
            {"event": "review_requested", "user": {"type": "User"}},
            {"event": "reviewed", "user": {"type": "User"}},
        ],
    )
    def test_skips_a_pull_request_once_anyone_was_asked_or_reviewed(
        self, event: dict[str, Any]
    ) -> None:
        """Should stop sending a pull request after its first request, even one a
        person removed, as request does."""
        assert waiting(self.timelines({7: [event]}), REPO, [listed(7)]) == []


class TestSweepWorkflow:
    """Tests that Relay - Sweep lists the fields that waiting reads."""

    def test_lists_the_fields_and_starts_the_gate(self) -> None:
        path = Path(__file__).resolve().parents[2] / "workflows" / "relay.sweep.yaml"
        steps = yaml.safe_load(path.read_text())["jobs"]["sweep"]["steps"]
        script = "\n".join(s.get("run", "") for s in steps)
        for field in ("author:", "requested:", "isCrossRepository:", "labels:"):
            assert field in script
        assert "request_review.py --waiting" in script

    def test_warns_on_a_github_fault(self) -> None:
        """Should treat status 75 of the review request step as a warning, like the
        other steps."""
        path = Path(__file__).resolve().parents[2] / "workflows" / "relay.sweep.yaml"
        steps = yaml.safe_load(path.read_text())["jobs"]["sweep"]["steps"]
        (step,) = [s for s in steps if "--waiting" in s.get("run", "")]
        assert "== 75" in step["run"]


class TestEngaged:
    """Tests whether a reviewer was asked or a person reviewed."""

    def test_counts_a_request(self) -> None:
        assert engaged([{"event": "review_requested", "bot": True}])

    def test_counts_a_review_by_a_person(self) -> None:
        assert engaged([{"event": "reviewed", "bot": False}])

    def test_ignores_a_review_by_a_bot(self) -> None:
        assert not engaged([{"event": "reviewed", "bot": True}])


class TestMain:
    """Tests the command line: its arguments, output, writes, and exit status."""

    def run(self, monkeypatch: pytest.MonkeyPatch, fake: Fake, *argv: str) -> None:
        def api(*args: str, retry: bool = True) -> str:
            return fake.api(*args) if retry else fake.write(*args)

        monkeypatch.setattr(gh, "api", api)
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(sys, "argv", ["request_review.py", *argv])
        request_review.main()

    def test_requests_without_a_retry_and_prints_the_decision(
        self,
        monkeypatch: pytest.MonkeyPatch,
        fake: Fake,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should send the write without a retry, since a failed write can land."""
        monkeypatch.setenv("REVIEWER", " someone ")
        self.run(monkeypatch, fake, "5", SHA)
        assert fake.writes == [(REVIEWERS, "-X", "POST", "-f", "reviewers[]=someone")]
        assert capsys.readouterr().out == "#5: requested someone\n"

    def test_requests_nothing_without_a_reviewer(
        self,
        monkeypatch: pytest.MonkeyPatch,
        fake: Fake,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        monkeypatch.delenv("REVIEWER", raising=False)
        self.run(monkeypatch, fake, "5", SHA)
        assert fake.writes == []
        assert capsys.readouterr().out == "no REVIEWER set\n"

    def test_prints_the_waiting_pull_requests(
        self,
        monkeypatch: pytest.MonkeyPatch,
        tmp_path: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        pulls = tmp_path / "pulls.json"
        pulls.write_text(json.dumps([listed(5), listed(6, author="someone")]))
        self.run(monkeypatch, Fake(), "--waiting", str(pulls))
        assert capsys.readouterr().out == "5\n"

    def test_exits_with_the_status_of_a_failed_read(
        self, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
    ) -> None:
        """Should keep status 75, so the sweep can tell a GitHub fault."""

        def fault(*args: str, retry: bool = True) -> str:
            raise subprocess.CalledProcessError(75, ["gh_api.sh", *args])

        pulls = tmp_path / "pulls.json"
        pulls.write_text(json.dumps([listed(5)]))
        monkeypatch.setattr(gh, "api", fault)
        monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
        monkeypatch.setattr(sys, "argv", ["request_review.py", "--waiting", str(pulls)])
        with pytest.raises(SystemExit) as exit:
            request_review.main()
        assert exit.value.code == 75
