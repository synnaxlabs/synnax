#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH, stub_env

SCRIPT = Path(__file__).resolve().parents[1] / "agent_gate.sh"


AGENT = "synnax-claude-code[bot]"
MARKER = "<!-- agent:fix -->"
UNREAD = "skip a person must read it and add agent/autofix first"


class Harness:
    """A fake gh serving one pull request, its comments, and its label events."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = stub_env(self.gh.bin_dir, GITHUB_REPOSITORY="synnaxlabs/synnax")
        self.pull()
        self.comments()
        self.events()

    def pull(
        self,
        author: str = AGENT,
        labels: tuple[str, ...] = (),
        state: str = "open",
        repo: str = "synnaxlabs/synnax",
        ref: str = "agent/claude/fix",
    ) -> None:
        pull = {
            "state": state,
            "user": {"login": author},
            "labels": [{"name": name} for name in labels],
            "head": {"sha": "head", "ref": ref, "repo": {"full_name": repo}},
        }
        self.gh.serve("api */pulls/7", pull)

    def comments(self, *comments: tuple[str, str, str]) -> None:
        body = [
            {"user": {"login": user}, "body": text, "created_at": at}
            for user, text, at in comments
        ]
        self.gh.serve("api */comments*", body)

    def events(self, *unlabeled_at: str) -> None:
        body = [
            {
                "event": "unlabeled",
                "label": {"name": "agent/needs-human"},
                "created_at": at,
            }
            for at in unlabeled_at
        ]
        self.gh.serve("api */events*", body)

    def labeled(self, *actors: tuple[str, str]) -> None:
        """Serves one event per (login, type) that added agent/autofix, oldest first."""
        body = [
            {
                "event": "labeled",
                "label": {"name": "agent/autofix"},
                "actor": {"login": login, "type": kind},
                "created_at": "2026-01-01T00:00:00Z",
            }
            for login, kind in actors
        ]
        self.gh.serve("api */events*", body)

    def permission(self, login: str, permission: str) -> None:
        self.gh.serve(
            f"api */collaborators/{login}/permission", {"permission": permission}
        )

    def run(self, sha: str = "", cap: str = "2") -> str:
        args = [str(SCRIPT), "7", "fix", cap] + ([sha] if sha else [])
        result = subprocess.run(
            args, env=self.env, capture_output=True, text=True, check=True
        )
        return result.stdout.strip()


def attempt(at: str, user: str = "github-actions[bot]") -> tuple[str, str, str]:
    return (user, f"{MARKER}\nAgent attempt", at)


@pytest.fixture
def gh(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestAgentGate:
    """Decides whether an agent may act on a pull request."""

    def test_should_run_the_first_attempt_on_an_agent_pull_request(
        self, gh: Harness
    ) -> None:
        assert gh.run() == "run 1"

    def test_should_run_on_a_person_pull_request_with_the_autofix_label(
        self, gh: Harness
    ) -> None:
        gh.pull(author="someone", labels=("agent/autofix",))
        assert gh.run() == "run 1"

    def test_should_skip_a_person_pull_request(self, gh: Harness) -> None:
        gh.pull(author="someone")
        assert gh.run().startswith("skip")

    def test_should_wait_for_a_person_on_the_branch_of_an_issue_agent(
        self, gh: Harness
    ) -> None:
        gh.pull(ref="agent/issue-5-7-ab")
        assert gh.run() == UNREAD

    def test_should_run_on_an_issue_branch_that_a_writer_labeled(
        self, gh: Harness
    ) -> None:
        gh.pull(ref="agent/issue-5-7-ab", labels=("agent/autofix",))
        gh.labeled(("github-actions[bot]", "Bot"), ("maintainer", "User"))
        gh.permission("maintainer", "write")
        assert gh.run() == "run 1"

    @pytest.mark.parametrize(
        "actors",
        [
            [("github-actions[bot]", "Bot")],
            [("maintainer", "User"), ("github-actions[bot]", "Bot")],
            [("reader", "User")],
            [],
        ],
        ids=["a bot", "a bot after a writer", "a reader", "nobody"],
    )
    def test_should_not_count_the_label_from_anyone_but_a_writer(
        self, gh: Harness, actors: list[tuple[str, str]]
    ) -> None:
        gh.pull(ref="agent/issue-5-7-ab", labels=("agent/autofix",))
        gh.labeled(*actors)
        gh.permission("maintainer", "write")
        gh.permission("reader", "read")
        gh.permission("github-actions[bot]", "write")
        assert gh.run() == gh.run(cap="-") == UNREAD

    def test_should_fail_when_the_label_events_cannot_be_read(
        self, gh: Harness
    ) -> None:
        gh.pull(ref="agent/issue-5-7-ab", labels=("agent/autofix",))
        gh.gh.fail("api */events*", "HTTP 404")
        with pytest.raises(subprocess.CalledProcessError):
            gh.run()

    def test_should_skip_a_fork(self, gh: Harness) -> None:
        gh.pull(repo="someone/synnax")
        assert gh.run().startswith("skip")

    def test_should_skip_a_closed_pull_request(self, gh: Harness) -> None:
        gh.pull(state="closed")
        assert gh.run().startswith("skip")

    def test_should_skip_a_pull_request_that_waits_for_a_person(
        self, gh: Harness
    ) -> None:
        gh.pull(labels=("agent/needs-human",))
        assert gh.run().startswith("skip")

    def test_should_skip_when_the_head_moved(self, gh: Harness) -> None:
        assert gh.run(sha="old").startswith("skip")
        assert gh.run(sha="head") == "run 1"

    def test_should_count_earlier_attempts(self, gh: Harness) -> None:
        gh.comments(attempt("2026-01-01T00:00:00Z"))
        assert gh.run() == "run 2"

    def test_should_stop_at_the_cap(self, gh: Harness) -> None:
        gh.comments(attempt("2026-01-01T00:00:00Z"), attempt("2026-01-02T00:00:00Z"))
        assert gh.run() == "stop"

    def test_should_ignore_markers_other_users_post(self, gh: Harness) -> None:
        gh.comments(
            attempt("2026-01-01T00:00:00Z", user="someone"),
            attempt("2026-01-02T00:00:00Z", user="someone"),
        )
        assert gh.run() == "run 1"

    def test_should_restart_the_count_when_a_person_removes_the_label(
        self, gh: Harness
    ) -> None:
        gh.comments(attempt("2026-01-01T00:00:00Z"), attempt("2026-01-02T00:00:00Z"))
        gh.events("2026-01-03T00:00:00Z")
        assert gh.run() == "run 1"


class TestWithoutCount:
    """Decides only the skip when the caller passes no cap."""

    def test_should_run_without_reading_the_attempts(self, gh: Harness) -> None:
        gh.comments(attempt("2026-01-02T00:00:00Z"), attempt("2026-01-03T00:00:00Z"))
        assert gh.run(cap="-") == "run"
        paths = [c[1] for c in gh.gh.calls()]
        assert paths == ["repos/synnaxlabs/synnax/pulls/7"]

    @pytest.mark.parametrize(
        ("pull", "reason"),
        [
            ({"author": "someone"}, "an agent did not open the pull request"),
            ({"state": "closed"}, "the pull request is closed"),
            ({"repo": "fork/synnax"}, "the pull request comes from a fork"),
            (
                {"labels": ("agent/needs-human",)},
                "the pull request waits for a person",
            ),
        ],
    )
    def test_should_skip_as_with_a_cap(
        self, gh: Harness, pull: dict[str, Any], reason: str
    ) -> None:
        gh.pull(**pull)
        assert gh.run(cap="-") == gh.run() == f"skip {reason}"

    def test_should_skip_when_the_head_moved(self, gh: Harness) -> None:
        assert gh.run("other", cap="-") == "skip the head moved"
