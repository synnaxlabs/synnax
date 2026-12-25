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
        self.env = stub_env(self.gh.bin_dir, GITHUB_REPOSITORY="synnaxlabs/synnax")
        self.node: dict[str, Any] = {}
        self.bodies: list[dict[str, Any]] = []
        self.answers([])
        self.pull("someone")
        self.commits(commit())
        self.reviews("head", review())

    def pull(self, author: str, *labels: str, fork: bool = False) -> None:
        """Sets the account that opened the pull request, its labels, and whether its
        head is in a fork."""
        bot = author.endswith("[bot]")
        names = labels or ("review/bot",)
        self.node = {
            "headRefOid": "head",
            "baseRefName": "main",
            "isCrossRepository": fork,
            "author": {
                "__typename": "Bot" if bot else "User",
                "login": author.removesuffix("[bot]"),
            },
            "labels": {"nodes": [{"name": n} for n in names]},
        }
        repo = "someone/synnax" if fork else "synnaxlabs/synnax"
        self.gh.serve(
            "api */pulls/42",
            {
                "state": "open",
                "user": {"login": author},
                "labels": [{"name": n} for n in names],
                "head": {"sha": "head", "ref": "fix", "repo": {"full_name": repo}},
            },
        )
        self.graphql()

    def auto_merge(self, by: str | None) -> None:
        """Sets the type of the account that turned auto-merge on, or None for off."""
        request = None if by is None else {"enabledBy": {"__typename": by}}
        self.node["autoMergeRequest"] = request
        self.graphql()

    def review_bodies(self, *bodies: dict[str, Any]) -> None:
        """Sets the reviews that people left on the pull request."""
        self.bodies = list(bodies)
        self.graphql()

    def answers(self, comments: list[dict[str, Any]]) -> None:
        """Sets the comments on the pull request."""
        self.gh.serve("api */issues/42/comments*", comments)

    def graphql(self) -> None:
        """Serves the pull request query of the gate, then the reviews query of
        review_bodies.sh."""
        reviews = {
            "author": self.node["author"],
            "reviews": {
                "pageInfo": {"hasNextPage": False, "endCursor": None},
                "nodes": self.bodies,
            },
        }
        self.gh.serve_each(
            "api graphql",
            {"data": {"repository": {"pullRequest": self.node}}},
            {"data": {"repository": {"pullRequest": reviews}}},
        )

    def commits(self, *commits: dict[str, object]) -> None:
        """Sets the commits on the pull request's branch."""
        self.gh.serve("api */pulls/42/commits*", list(commits))

    def reviews(self, sha: str, *runs: dict[str, Any]) -> None:
        """Sets the Sedosaur Review check runs of a commit."""
        self.gh.serve(f"api */commits/{sha}/check-runs*", {"check_runs": list(runs)})

    def execute(self) -> subprocess.CompletedProcess[str]:
        """Runs the script on pull request 42."""
        return subprocess.run(
            [str(SCRIPT), "42"], env=self.env, capture_output=True, text=True
        )

    def report(self) -> tuple[str, str, str]:
        """Runs the script and returns the (state, description, head) it reports."""
        result = self.execute()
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
        [call] = [c for c in harness.gh.calls() if "check-runs" in c[1]]
        assert "check_name=Sedosaur%20Review" in call[1]
        assert "filter=all" in call[1]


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
        result = harness.execute()
        assert result.returncode != 0
        assert result.stdout == ""

    def test_fails_loud_when_a_permission_cannot_be_read(
        self, harness: Harness
    ) -> None:
        harness.gh.fail("api */collaborators/maintainer/permission", "HTTP 403")
        result = harness.execute()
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

    @pytest.mark.parametrize(
        ("sha", "state"), [("head", "success"), ("earlier", "pending")]
    )
    def test_requires_an_approval_of_the_head_while_a_bot_merges_it(
        self, harness: Harness, sha: str, state: str
    ) -> None:
        """Should pend a review/human head that nobody approved while the auto-merge
        of an earlier approval is still on."""
        harness.pull("dependabot[bot]", "review/human")
        harness.auto_merge("Bot")
        harness.gh.serve("api */pulls/42/reviews*", [verdict(sha=sha)])
        harness.gh.serve(
            "api */collaborators/maintainer/permission", {"permission": "write"}
        )
        assert harness.run()[0] == state

    @pytest.mark.parametrize(
        ("tier", "by"),
        [("review/human", None), ("review/human", "User"), ("review/bot", "Bot")],
    )
    def test_needs_no_approval_for_other_merges(
        self, harness: Harness, tier: str, by: str | None
    ) -> None:
        """Should pass without an approval when a person merges the pull request or its
        tier is review/bot."""
        harness.pull("dependabot[bot]", tier)
        harness.auto_merge(by)
        assert harness.run() == ("success", "Dependabot wrote every commit")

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

    @pytest.mark.parametrize("route", ["api graphql", "api */check-runs*"])
    def test_retries_an_empty_response(self, harness: Harness, route: str) -> None:
        """Should decide from the retry when GitHub answers a read with nothing."""
        harness.env["GH_API_RETRY_DELAY"] = "0"
        harness.gh.fail(route, "unexpected end of JSON input")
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

    def test_reads_the_pull_request_once_through_graphql(
        self, harness: Harness
    ) -> None:
        """Should read the pull request through REST only in the agent gate, and only
        once all else passes."""
        harness.report()
        calls = [c[1] for c in harness.gh.calls()]
        assert calls.count("graphql") == 1
        assert sum(c.endswith("/pulls/42") for c in calls) == 1
        harness.pull("someone", "core")
        harness.report()
        calls = [c[1] for c in harness.gh.calls()]
        assert sum(c.endswith("/pulls/42") for c in calls) == 1

    def test_reports_a_ghost_author(self, harness: Harness) -> None:
        """Should keep the fields in place when the author's account is gone."""
        harness.node["author"] = None
        harness.graphql()
        assert harness.report() == ("success", "Sedosaur scored the head 5/5", "head")


class TestHold:
    """Tests for the hold label."""

    def test_pends_a_held_pull_request_with_a_passing_review(
        self, harness: Harness
    ) -> None:
        harness.pull("someone", "review/bot", "hold")
        assert harness.run() == ("pending", "held: remove the hold label to merge")

    def test_pends_a_held_dependabot_pull_request(self, harness: Harness) -> None:
        harness.pull("dependabot[bot]", "hold")
        assert harness.run()[0] == "pending"


AGENT = "synnax-claude-code[bot]"


def body(
    id: int = 1, state: str = "APPROVED", login: str = "maintainer"
) -> dict[str, Any]:
    """A review with a body that a person left on the pull request."""
    return {
        "databaseId": id,
        "author": {"login": login, "__typename": "User"},
        "state": state,
        "body": "nit: rename x",
        "submittedAt": EARLIER,
        "lastEditedAt": None,
        "url": f"https://github.com/synnaxlabs/synnax/pull/42#review-{id}",
    }


def answer(id: int = 1, changed: str = EARLIER) -> dict[str, Any]:
    """An agent comment that answers a version of a review body."""
    return {
        "user": {"login": AGENT, "type": "Bot"},
        "body": f"Done.\n<!-- agent:review {id} {changed} -->",
    }


class TestReviewBodies:
    """Tests for an agent pull request, which waits for an agent answer to each review
    body from a person."""

    @pytest.fixture(autouse=True)
    def agent(self, harness: Harness) -> None:
        harness.pull(AGENT)
        TestFork.permission(harness, "maintainer", "write")

    def test_passes_without_a_body(self, harness: Harness) -> None:
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")

    @pytest.mark.parametrize("state", ["APPROVED", "COMMENTED", "CHANGES_REQUESTED"])
    def test_pends_on_a_body_without_an_answer(
        self, harness: Harness, state: str
    ) -> None:
        harness.review_bodies(body(state=state))
        assert harness.run() == (
            "pending",
            "waiting for agent answers to review bodies: 1 (agent/needs-human skips)",
        )

    def test_counts_each_body_without_an_answer(self, harness: Harness) -> None:
        harness.review_bodies(body(1), body(2), body(3))
        harness.answers([answer(2)])
        assert harness.run()[1].startswith(
            "waiting for agent answers to review bodies: 2 "
        )

    def test_passes_a_body_without_write_access(self, harness: Harness) -> None:
        TestFork.permission(harness, "reader", "read")
        harness.review_bodies(body(login="reader"))
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")

    def test_passes_once_an_agent_answers(self, harness: Harness) -> None:
        harness.review_bodies(body())
        harness.answers([answer()])
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")

    def test_passes_a_body_of_the_author(self, harness: Harness) -> None:
        harness.review_bodies(body(login="synnax-claude-code"))
        assert harness.run()[0] == "success"

    def test_leaves_a_pull_request_that_waits_for_a_person(
        self, harness: Harness
    ) -> None:
        harness.pull(AGENT, "review/bot", "agent/needs-human")
        harness.review_bodies(body())
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")

    def test_pends_a_labeled_autofix_pull_request(self, harness: Harness) -> None:
        harness.pull("someone", "review/human", "agent/autofix")
        harness.review_bodies(body())
        assert harness.run()[0] == "pending"

    def test_leaves_a_pull_request_a_person_opened(self, harness: Harness) -> None:
        harness.pull("someone", "review/bot")
        harness.review_bodies(body())
        assert harness.run() == ("success", "Sedosaur scored the head 5/5")
        assert not any("comments" in c[1] for c in harness.gh.calls())

    def test_reports_the_sedosaur_verdict_first(self, harness: Harness) -> None:
        harness.review_bodies(body())
        harness.reviews("head", review(4))
        assert harness.run()[0] == "failure"

    def test_fails_loud_when_the_bodies_cannot_be_read(self, harness: Harness) -> None:
        harness.review_bodies(body())
        harness.gh.fail("api */issues/42/comments*", "HTTP 502", times=9)
        harness.env["GH_API_RETRY_DELAY"] = "0"
        result = harness.execute()
        assert result.returncode != 0
        assert result.stdout == ""

    def test_fails_loud_when_the_agent_gate_cannot_read(self, harness: Harness) -> None:
        harness.gh.fail("api */pulls/42", "HTTP 502", times=9)
        harness.env["GH_API_RETRY_DELAY"] = "0"
        result = harness.execute()
        assert result.returncode != 0
        assert result.stdout == ""
