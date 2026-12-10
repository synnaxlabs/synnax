#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH

SCRIPT = Path(__file__).resolve().parents[1] / "check_review.sh"


EARLIER = "2026-11-07T20:07:30Z"
LATER = "2026-11-07T20:09:05Z"


def review(
    score: int | None = 5,
    conclusion: str | None = "success",
    *,
    started: str = EARLIER,
    key: str = "42:main",
    app: str = "sedosaur",
) -> dict[str, Any]:
    """A check run of a Sedosaur review."""
    title = f"Confidence Score: {score}/5"
    if score is None:
        title = "The review ended with failure"
    return {
        "app": {"slug": app},
        "external_id": key,
        "started_at": started,
        "conclusion": conclusion,
        "output": {"title": title},
    }


class Harness:
    """A fake gh serving one pull request and the records the gate reads."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
        }
        self.runs: dict[str, list[dict[str, Any]]] = {}
        self.last = "head"
        self.pull("someone")
        self.commits(commit())
        self.reviews("head", review())

    def pull(self, author: str, *labels: str, fork: bool = False) -> None:
        """Sets the account that opened the pull request, its labels, and whether its
        head is in a fork."""
        bot = author.endswith("[bot]")
        self.node = {
            "headRefOid": "head",
            "baseRefName": "main",
            "isCrossRepository": fork,
            "author": {
                "__typename": "Bot" if bot else "User",
                "login": author.removesuffix("[bot]"),
            },
            "labels": {"nodes": [{"name": n} for n in labels or ("review/bot",)]},
        }
        self.serve()

    def last_commit(self, sha: str) -> None:
        """Sets the last commit of the pull request's commit list."""
        self.last = sha
        self.serve()

    def commits(self, *commits: dict[str, object]) -> None:
        """Sets the commits on the pull request's branch."""
        self.gh.serve("api */pulls/42/commits*", list(commits))

    def reviews(self, sha: str, *runs: dict[str, Any]) -> None:
        """Sets the Sedosaur Review check runs of a commit."""
        self.runs[sha] = list(runs)
        self.serve()

    def suites(self, sha: str) -> dict[str, Any]:
        """Returns the check suites of a commit as GraphQL serves them."""
        by_app: dict[str, list[dict[str, Any]]] = {}
        for run in self.runs.get(sha, []):
            by_app.setdefault(run["app"]["slug"], []).append(
                {
                    "externalId": run["external_id"],
                    "startedAt": run["started_at"],
                    "conclusion": (run["conclusion"] or "").upper() or None,
                    "title": run["output"]["title"],
                }
            )
        return {
            "checkSuites": {
                "nodes": [
                    {"app": {"slug": app}, "checkRuns": {"nodes": nodes}}
                    for app, nodes in by_app.items()
                ]
            }
        }

    def serve(self) -> None:
        """Serves both GraphQL queries of the script from one response."""
        last = {"oid": self.last, **self.suites(self.last)}
        node = {**self.node, "commits": {"nodes": [{"commit": last}]}}
        repository = {"pullRequest": node, "object": self.suites("head")}
        self.gh.serve("api graphql", {"data": {"repository": repository}})

    def report(self) -> tuple[str, str, str]:
        """Runs the script and returns the (state, description, head) it reports."""
        result = subprocess.run(
            [str(SCRIPT), "42"], env=self.env, capture_output=True, text=True
        )
        assert result.returncode == 0, result.stderr
        state, description, head = result.stdout.rstrip("\n").split("\t")
        return state, description, head

    def run(self) -> tuple[str, str]:
        """Runs the script and returns the (state, description) it reports."""
        state, description, _ = self.report()
        return state, description


def commit(
    author: str = "dependabot[bot]",
    *,
    committer: str = "web-flow",
    verified: bool = True,
) -> dict[str, object]:
    """A commit on the pull request's branch."""
    return {
        "sha": "sha",
        "author": {"login": author},
        "committer": {"login": committer},
        "commit": {"verification": {"verified": verified}},
    }


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestReview:
    """Tests for the Sedosaur review requirement."""

    def test_passes_a_reviewed_head(self, harness: Harness) -> None:
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")

    def test_pends_without_a_review(self, harness: Harness) -> None:
        harness.reviews("head")
        state, description = harness.run()
        assert state == "pending"
        assert description == "waiting for the Sedosaur review of the head"

    def test_pends_while_the_review_runs(self, harness: Harness) -> None:
        harness.reviews("head", review(None, None))
        assert harness.run()[0] == "pending"

    def test_fails_a_review_that_failed(self, harness: Harness) -> None:
        harness.reviews("head", review(None, "failure"))
        state, description = harness.run()
        assert state == "failure"
        assert description == "the Sedosaur review of the head ended failure"

    def test_rejects_a_review_of_an_earlier_commit(self, harness: Harness) -> None:
        harness.reviews("head")
        harness.reviews("earlier", review())
        assert harness.run()[0] == "pending"

    def test_ignores_another_app(self, harness: Harness) -> None:
        harness.reviews("head", review(app="someone"))
        assert harness.run()[0] == "pending"

    def test_ignores_a_review_for_another_base(self, harness: Harness) -> None:
        harness.reviews("head", review(key="42:release/0.57"))
        assert harness.run()[0] == "pending"

    def test_ignores_a_review_of_another_pull_request(self, harness: Harness) -> None:
        harness.reviews("head", review(key="43:main"))
        assert harness.run()[0] == "pending"

    def test_takes_the_newest_review(self, harness: Harness) -> None:
        harness.reviews("head", review(5, started=LATER), review(2))
        assert harness.run()[0] == "success"

    def test_rejects_an_earlier_success(self, harness: Harness) -> None:
        harness.reviews("head", review(5), review(None, "cancelled", started=LATER))
        assert harness.run() == (
            "failure",
            "the Sedosaur review of the head ended cancelled",
        )

    def test_asks_only_for_the_sedosaur_check_runs(self, harness: Harness) -> None:
        harness.run()
        [call] = [c for c in harness.gh.calls() if c[1] == "graphql"]
        query = next(a for a in call if a.startswith("query="))
        assert 'checkName: "Sedosaur Review", checkType: ALL' in query

    def test_reads_the_head_when_it_is_not_the_last_commit(
        self, harness: Harness
    ) -> None:
        """Should read the reviews of the head when the commit list ends elsewhere."""
        harness.last_commit("older")
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")
        reads = [c for c in harness.gh.calls() if c[1] == "graphql"]
        assert len(reads) == 2
        assert "oid=head" in reads[1]

    def test_ignores_the_reviews_of_another_last_commit(self, harness: Harness) -> None:
        harness.last_commit("older")
        harness.reviews("older", review())
        harness.reviews("head")
        assert harness.run() == (
            "pending",
            "waiting for the Sedosaur review of the head",
        )


class TestScore:
    """Tests for the Sedosaur confidence score requirement."""

    def test_fails_below_five(self, harness: Harness) -> None:
        harness.reviews("head", review(4))
        state, description = harness.run()
        assert state == "failure"
        assert description == "Sedosaur scored the head 4/5, not 5/5"

    def test_fails_without_a_score(self, harness: Harness) -> None:
        harness.reviews("head", review(None))
        assert harness.run() == ("failure", "Sedosaur left no score on the head")


def verdict(
    login: str = "maintainer",
    state: str = "APPROVED",
    *,
    sha: str = "head",
    kind: str = "User",
) -> dict[str, Any]:
    """A review that a person left on a commit of the pull request."""
    return {
        "user": {"login": login, "type": kind},
        "state": state,
        "commit_id": sha,
    }


class TestFork:
    """Tests for pull requests from forks, which also need a signed CLA and a
    maintainer's approval of the head."""

    @pytest.fixture(autouse=True)
    def fork(self, harness: Harness) -> None:
        harness.pull("someone", "review/human", fork=True)
        self.cla(harness, "success")
        self.verdicts(harness, verdict())
        self.permission(harness, "maintainer", "write")

    @staticmethod
    def cla(harness: Harness, state: str | None) -> None:
        statuses = [] if state is None else [{"context": "license/cla", "state": state}]
        harness.gh.serve("api */commits/head/status", {"statuses": statuses})

    @staticmethod
    def verdicts(harness: Harness, *reviews: dict[str, Any]) -> None:
        harness.gh.serve("api */pulls/42/reviews*", list(reviews))

    @staticmethod
    def permission(harness: Harness, login: str, permission: str) -> None:
        harness.gh.serve(
            f"api */collaborators/{login}/permission", {"permission": permission}
        )

    def test_passes_a_signed_approved_reviewed_fork(self, harness: Harness) -> None:
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")

    @pytest.mark.parametrize("state", [None, "pending", "failure"])
    def test_pends_without_a_signed_cla(
        self, harness: Harness, state: str | None
    ) -> None:
        self.cla(harness, state)
        assert harness.run() == (
            "pending",
            "waiting for the contributor license agreement",
        )

    def test_pends_without_an_approval(self, harness: Harness) -> None:
        self.verdicts(harness)
        assert harness.run() == (
            "pending",
            "waiting for a maintainer to approve the head",
        )

    def test_rejects_an_approval_of_an_earlier_commit(self, harness: Harness) -> None:
        self.verdicts(harness, verdict(sha="earlier"))
        assert harness.run()[0] == "pending"

    @pytest.mark.parametrize("permission", ["read", "none"])
    def test_rejects_an_approval_without_write_access(
        self, harness: Harness, permission: str
    ) -> None:
        self.permission(harness, "maintainer", permission)
        assert harness.run()[0] == "pending"

    def test_rejects_an_approval_from_a_bot(self, harness: Harness) -> None:
        self.verdicts(harness, verdict(kind="Bot"))
        assert harness.run()[0] == "pending"

    def test_rejects_an_approval_the_maintainer_took_back(
        self, harness: Harness
    ) -> None:
        self.verdicts(harness, verdict(), verdict(state="CHANGES_REQUESTED"))
        assert harness.run()[0] == "pending"

    def test_takes_the_last_verdict_across_pages(self, harness: Harness) -> None:
        harness.gh.serve(
            "api */pulls/42/reviews*",
            [verdict()],
            [verdict(state="CHANGES_REQUESTED")],
        )
        assert harness.run()[0] == "pending"

    def test_ignores_a_comment_after_an_approval(self, harness: Harness) -> None:
        self.verdicts(harness, verdict(), verdict(state="COMMENTED"))
        assert harness.run()[0] == "success"

    def test_takes_any_maintainer_approval(self, harness: Harness) -> None:
        self.verdicts(harness, verdict("reader"), verdict())
        self.permission(harness, "reader", "read")
        assert harness.run()[0] == "success"

    def test_fails_loud_when_the_reviews_cannot_be_read(self, harness: Harness) -> None:
        harness.gh.fail("api */pulls/42/reviews*", "HTTP 404", times=1)
        result = subprocess.run(
            [str(SCRIPT), "42"], env=harness.env, capture_output=True, text=True
        )
        assert result.returncode != 0
        assert result.stdout == ""

    def test_fails_loud_when_a_permission_cannot_be_read(
        self, harness: Harness
    ) -> None:
        harness.gh.fail("api */collaborators/maintainer/permission", "HTTP 403")
        result = subprocess.run(
            [str(SCRIPT), "42"], env=harness.env, capture_output=True, text=True
        )
        assert result.returncode != 0
        assert result.stdout == ""

    def test_waits_for_the_sedosaur_review(self, harness: Harness) -> None:
        harness.reviews("head")
        assert harness.run() == (
            "pending",
            "waiting for the Sedosaur review of the head",
        )

    def test_waits_for_a_tier_first(self, harness: Harness) -> None:
        harness.pull("someone", "core", fork=True)
        assert harness.run()[0] == "pending"


class TestDependabot:
    """Tests for the Dependabot exemption from the Sedosaur review."""

    @pytest.fixture(autouse=True)
    def unreviewed(self, harness: Harness) -> None:
        harness.pull("dependabot[bot]")
        harness.reviews("head")

    def test_passes_without_a_review(self, harness: Harness) -> None:
        assert harness.run() == ("success", "Dependabot wrote every commit")

    def test_pends_on_a_commit_someone_else_wrote(self, harness: Harness) -> None:
        harness.commits(commit(), commit("someone", committer="someone"))
        assert harness.run()[0] == "pending"

    def test_pends_on_a_forged_author(self, harness: Harness) -> None:
        harness.commits(commit(committer="someone"))
        assert harness.run()[0] == "pending"

    def test_pends_on_an_unsigned_commit(self, harness: Harness) -> None:
        harness.commits(commit(verified=False))
        assert harness.run()[0] == "pending"

    def test_requires_dependabot_to_open_it(self, harness: Harness) -> None:
        harness.pull("someone")
        assert harness.run()[0] == "pending"


class TestTier:
    """Tests for the review tier label requirement."""

    def test_pends_without_a_tier(self, harness: Harness) -> None:
        harness.pull("someone", "core")
        state, description = harness.run()
        assert state == "pending"
        assert description == "waiting for one label: review/bot or review/human"

    def test_pends_on_a_retired_tier(self, harness: Harness) -> None:
        harness.pull("someone", "review/light")
        assert harness.run()[0] == "pending"

    def test_pends_on_two_tiers(self, harness: Harness) -> None:
        harness.pull("someone", "review/bot", "review/human")
        assert harness.run()[0] == "pending"

    def test_passes_a_bot_tier_without_a_human(self, harness: Harness) -> None:
        harness.pull("someone", "core", "review/bot")
        assert harness.run()[0] == "success"

    def test_passes_a_human_tier_without_an_approval(self, harness: Harness) -> None:
        harness.pull("someone", "review/human")
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")

    def test_retries_an_empty_response(self, harness: Harness) -> None:
        """Should decide from the retry when GitHub answers a read with nothing."""
        harness.env["GH_API_RETRY_DELAY"] = "0"
        harness.gh.fail("api graphql", "unexpected end of JSON input")
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")


class TestHead:
    """Tests for the commit the script reports it judged."""

    def test_reports_the_head_it_judged(self, harness: Harness) -> None:
        assert harness.report()[2] == "head"

    def test_reports_the_head_while_it_waits_for_a_tier(self, harness: Harness) -> None:
        harness.pull("someone", "core")
        assert harness.report() == (
            "pending",
            "waiting for one label: review/bot or review/human",
            "head",
        )

    def test_reports_the_head_of_a_dependabot_pull_request(
        self, harness: Harness
    ) -> None:
        harness.pull("dependabot[bot]")
        assert harness.report()[::2] == ("success", "head")

    def test_reads_once_through_graphql(self, harness: Harness) -> None:
        harness.report()
        assert [c[1] for c in harness.gh.calls()] == ["graphql"]
