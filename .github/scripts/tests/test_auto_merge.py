#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH, stub_env

SCRIPT = Path(__file__).resolve().parents[1] / "auto_merge.sh"
BOT = "synnax-claude-code[bot]"
DEPENDABOT = "dependabot[bot]"

Run = Callable[[dict[str, Any]], tuple[str, list[str]]]


def execute(
    env: dict[str, str], *, check: bool = False, **values: str
) -> subprocess.CompletedProcess[str]:
    """Runs the script on pull request 7, with values added to env."""
    return subprocess.run(
        [str(SCRIPT), "7"],
        env={**env, **values},
        capture_output=True,
        text=True,
        check=check,
    )


ENABLE = ["pr", "merge", "7", "--repo", "synnaxlabs/synnax", "--auto", "--squash"]
TIMEOUT = FakeGH.failure(
    "GraphQL: Pull request Unable to determine if workflow can be created or updated "
    "due to timeout; `workflows` scope may be required. (enablePullRequestAutoMerge)"
)


def merges(gh: FakeGH) -> list[list[str]]:
    """Returns the gh pr merge calls so far."""
    return [c for c in gh.calls() if c[:2] == ["pr", "merge"]]


def pull(
    labels: list[str],
    *,
    enabled_by: str | None = None,
    draft: bool = False,
    base: str = "main",
    state: str = "open",
    author: str = "emilbon99",
) -> dict[str, Any]:
    return {
        "state": state,
        "user": {"login": author},
        "labels": [{"name": n} for n in labels],
        "draft": draft,
        "base": {"ref": base},
        "head": {"sha": "head7"},
        "auto_merge": None
        if enabled_by is None
        else {"enabled_by": {"login": enabled_by}},
    }


def listed(*, enabled_by: str) -> dict[str, Any]:
    return {
        "number": 7,
        "head": {"sha": "head7"},
        "auto_merge": {"enabled_by": {"login": enabled_by}},
    }


@pytest.fixture
def gh(tmp_path: Path) -> FakeGH:
    return FakeGH(tmp_path)


@pytest.fixture
def env(gh: FakeGH) -> dict[str, str]:
    return stub_env(gh.bin_dir, GITHUB_REPOSITORY="synnaxlabs/synnax")


@pytest.fixture
def run(gh: FakeGH, env: dict[str, str]) -> Run:
    gh.serve("pr merge")
    gh.serve("api graphql", queue(None))

    def run(pr: dict[str, Any]) -> tuple[str, list[str]]:
        gh.serve("api */pulls/7", pr)
        out = execute(env, check=True)
        return out.stdout.strip(), [" ".join(c) for c in merges(gh)]

    return run


class TestAutoMerge:
    def test_turns_on_for_a_bot_tier_pull_request(self, run: Run) -> None:
        """Should turn auto-merge on for a review/bot pull request into main."""
        decision, calls = run(pull(["review/bot"]))
        assert decision == "enabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --auto --squash"]

    def test_turns_on_for_a_release_branch(self, gh: FakeGH, run: Run) -> None:
        """Should turn auto-merge on for a review/bot pull request into a release
        branch, then check it is up to date."""
        gh.serve("api */pulls", [listed(enabled_by=BOT)])
        gh.serve("api */compare/*", {"behind_by": 0})
        decision, _ = run(pull(["review/bot"], base="release/0.60"))
        assert decision == "enabled\n#7 unchanged: the pull request is up to date"

    @pytest.mark.parametrize("enabled_by", [None, BOT, "emilbon99"])
    def test_updates_a_behind_release_pull_request(
        self, gh: FakeGH, run: Run, enabled_by: str | None
    ) -> None:
        """Should update a qualifying release pull request that is behind, whether
        auto-merge was on before or not."""
        gh.serve("api */pulls", [listed(enabled_by=enabled_by or BOT)])
        gh.serve("api */compare/*", {"behind_by": 3})
        gh.serve("api */update-branch")
        decision, _ = run(
            pull(["review/bot"], base="release/0.60", enabled_by=enabled_by)
        )
        assert decision.endswith("#7 updated")
        compare = [c[1] for c in gh.calls() if "/compare/" in c[1]]
        assert compare == ["repos/synnaxlabs/synnax/compare/release/0.60...head7"]

    def test_updates_a_person_auto_merge_release_pull_request(
        self, gh: FakeGH, run: Run
    ) -> None:
        """Should update a behind review/human release pull request whose auto-merge a
        person turned on, and leave its auto-merge on."""
        gh.serve("api */pulls", [listed(enabled_by="emilbon99")])
        gh.serve("api */compare/*", {"behind_by": 1})
        gh.serve("api */update-branch")
        pr = pull(["review/human"], base="release/0.60", enabled_by="emilbon99")
        decision, calls = run(pr)
        assert decision == "unchanged\n#7 updated"
        assert calls == []

    def test_leaves_a_release_pull_request_without_auto_merge(
        self, gh: FakeGH, run: Run
    ) -> None:
        """Should not update a behind release pull request without auto-merge."""
        gh.serve("api */pulls", [])
        decision, _ = run(pull(["review/human"], base="release/0.60"))
        assert decision == "unchanged"
        assert not any(c[1].endswith("/update-branch") for c in gh.calls())

    @pytest.mark.parametrize(("state", "stacked"), [("open", True), ("closed", False)])
    def test_never_updates_other_release_pull_requests(
        self, gh: FakeGH, run: Run, state: str, stacked: bool
    ) -> None:
        """Should not read or update a stacked or closed release pull request."""
        gh.serve("api graphql", queue(None, stacked=stacked))
        run(pull(["review/bot"], base="release/0.60", state=state))
        assert not any(c[1].endswith("/pulls") for c in gh.calls())

    def test_leaves_a_bot_tier_pull_request_already_on(self, run: Run) -> None:
        """Should not call gh when auto-merge is already on."""
        decision, calls = run(pull(["review/bot"], enabled_by=BOT))
        assert decision == "unchanged"
        assert calls == []

    @pytest.mark.parametrize(
        "pr",
        [
            pull(["review/human"]),
            pull(["review/bot", "review/human"]),
            pull(["review/bot"], draft=True),
            pull(["review/bot"], base="feature"),
            pull(["review/bot", "agent/needs-human"]),
            pull([]),
        ],
    )
    def test_never_turns_on_for_others(self, run: Run, pr: dict[str, Any]) -> None:
        """Should not turn auto-merge on for a pull request that does not qualify."""
        decision, calls = run(pr)
        assert decision == "unchanged"
        assert calls == []

    def test_leaves_a_stacked_pull_request(self, gh: FakeGH, run: Run) -> None:
        """Should succeed with a notice, and not turn auto-merge on, for a pull request
        in a stack that the REST API leaves out."""
        gh.serve("api graphql", queue(None, stacked=True))
        decision, calls = run(pull(["review/bot"]))
        assert decision == "::notice::unchanged: the pull request is in a stack"
        assert calls == []

    def test_leaves_a_pull_request_stacked_after_the_stack_read(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should succeed with a notice when the pull request joins a stack between the
        stack read and the call that turns auto-merge on."""
        gh.serve("api graphql", queue(None))
        gh.serve("api */pulls/7", pull(["review/bot"]))
        gh.fail(
            "pr merge",
            "GraphQL: Auto-merge is not supported for stacked pull requests. "
            "(enablePullRequestAutoMerge)",
        )
        out = execute(env)
        assert out.returncode == 0
        assert out.stdout.strip() == (
            "::notice::unchanged: the pull request is in a stack"
        )

    @pytest.mark.parametrize(
        ("now", "code", "decision"),
        [
            ("feature", 0, "::notice::unchanged: the base changed to feature"),
            ("main", 1, ""),
        ],
    )
    def test_reads_the_base_again_when_github_finds_no_branch_rules(
        self, gh: FakeGH, env: dict[str, str], now: str, code: int, decision: str
    ) -> None:
        """Should succeed with a notice only when the base changed from main between
        the read and the call that turns auto-merge on."""
        gh.serve("api graphql", queue(None))
        gh.serve_each(
            "api */pulls/7", pull(["review/bot"]), pull(["review/bot"], base=now)
        )
        gh.fail(
            "pr merge",
            "GraphQL: Pull request Protected branch rules not configured for this "
            "branch (enablePullRequestAutoMerge)",
        )
        out = execute(env)
        assert out.returncode == code
        assert out.stdout.strip() == decision

    def test_fails_when_the_stack_cannot_be_read(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should fail, not turn auto-merge on, when GitHub rejects the stack read."""
        gh.serve("pr merge")
        gh.serve("api */pulls/7", pull(["review/bot"]))
        gh.fail("api graphql", "HTTP 401: Bad credentials")
        out = execute(env)
        assert out.returncode != 0
        assert merges(gh) == []

    def test_turns_off_its_own_auto_merge(self, run: Run) -> None:
        """Should turn off auto-merge it turned on once the pull request is raised to
        review/human."""
        decision, calls = run(pull(["review/bot", "review/human"], enabled_by=BOT))
        assert decision == "disabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]

    def test_turns_off_its_own_auto_merge_when_the_agents_stop(self, run: Run) -> None:
        """Should leave the merge of a pull request that waits for a person to that
        person."""
        labels = ["review/bot", "agent/needs-human"]
        decision, calls = run(pull(labels, enabled_by=BOT))
        assert decision == "disabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]

    def test_keeps_a_person_auto_merge_when_the_agents_stop(self, run: Run) -> None:
        labels = ["review/bot", "agent/needs-human"]
        assert run(pull(labels, enabled_by="emilbon99")) == ("unchanged", [])

    def test_keeps_a_person_auto_merge(self, run: Run) -> None:
        """Should keep auto-merge that the author turned on for a review/human pull
        request."""
        decision, calls = run(pull(["review/human"], enabled_by="emilbon99"))
        assert decision == "unchanged"
        assert calls == []

    @pytest.mark.parametrize(
        "pr",
        [
            pull(["review/bot"], enabled_by=BOT, base="feature", state="closed"),
            pull(["review/bot", "review/human"], enabled_by=BOT, state="closed"),
            pull(["review/bot"], state="closed"),
        ],
    )
    def test_leaves_a_closed_pull_request(self, run: Run, pr: dict[str, Any]) -> None:
        """Should not call gh for a merged or closed pull request, whose stale
        auto_merge field GitHub keeps."""
        decision, calls = run(pr)
        assert decision == "unchanged: the pull request is closed"
        assert calls == []

    def test_fails_when_an_open_pull_request_rejects_the_change(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should fail when gh rejects the change on an open pull request."""
        gh.serve("api graphql", queue(None))
        gh.serve("api */pulls/7", pull(["review/human"], enabled_by=BOT))
        out = execute(env)
        assert out.returncode != 0
        assert out.stdout == ""

    def test_names_the_missing_workflows_permission(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should fail with an error that names the workflows permission when GitHub
        refuses auto-merge on a pull request that changes a workflow."""
        gh.serve("api graphql", queue(None))
        gh.serve("api */pulls/7", pull(["review/bot"]))
        gh.fail(
            "pr merge",
            "GraphQL: Pull request refusing to allow a GitHub App to create or update "
            "workflow `.github/workflows/ci.yaml` without `workflows` permission "
            "(enablePullRequestAutoMerge)",
        )
        out = execute(env)
        assert out.returncode != 0
        assert out.stdout.startswith(
            "::error::The synnax-claude-code App has no workflows permission"
        )
        assert "without `workflows` permission" in out.stderr

    def test_retries_a_timeout(self, gh: FakeGH, env: dict[str, str]) -> None:
        """Should turn auto-merge on at the third try after GitHub times out twice."""
        gh.serve("api graphql", queue(None))
        gh.serve("api */pulls/7", pull(["review/bot"]))
        gh.serve_each("pr merge", TIMEOUT, TIMEOUT, {})
        out = execute(env, check=True, ENABLE_DELAY="0")
        assert out.stdout.strip() == "enabled"
        assert merges(gh) == [ENABLE] * 3

    def test_fails_after_three_timeouts(self, gh: FakeGH, env: dict[str, str]) -> None:
        """Should exit 1 with GitHub's error when each of the three tries times out."""
        gh.serve("api graphql", queue(None))
        gh.serve("api */pulls/7", pull(["review/bot"]))
        gh.serve_each("pr merge", TIMEOUT)
        out = execute(env, ENABLE_DELAY="0")
        assert out.returncode == 1
        assert out.stdout == ""
        assert "due to timeout" in out.stderr
        assert "timed out on all 3 tries" in out.stderr
        assert merges(gh) == [ENABLE] * 3

    def test_tries_another_error_one_time(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should fail at once, with no retry, on an error that is not the timeout."""
        gh.serve("api graphql", queue(None))
        gh.serve("api */pulls/7", pull(["review/bot"]))
        gh.serve_each("pr merge", FakeGH.failure("GraphQL: Something else"), {})
        out = execute(env, ENABLE_DELAY="0")
        assert out.returncode == 1
        assert merges(gh) == [ENABLE]

    @pytest.mark.parametrize("timeouts", [1, 3])
    @pytest.mark.parametrize(
        ("now", "decision"),
        [
            (pull(["review/bot"], enabled_by=BOT), "unchanged"),
            (
                pull(["review/bot"], enabled_by=BOT, state="closed"),
                "unchanged: the pull request is closed",
            ),
        ],
    )
    def test_accepts_a_timed_out_try_that_landed(
        self,
        gh: FakeGH,
        env: dict[str, str],
        timeouts: int,
        now: dict[str, Any],
        decision: str,
    ) -> None:
        """Should succeed with no further try when a try that timed out, the last one
        included, turned auto-merge on or the pull request merged since."""
        gh.serve("api graphql", queue(None))
        before = [pull(["review/bot"])] * timeouts
        gh.serve_each("api */pulls/7", *before, now)
        gh.serve_each("pr merge", TIMEOUT)
        out = execute(env, check=True, ENABLE_DELAY="0")
        assert out.stdout.strip() == decision
        assert merges(gh) == [ENABLE] * timeouts

    def test_obeys_a_hold_added_after_a_timeout(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should not try again when the pull request got a hold label meanwhile."""
        gh.serve("api graphql", queue(None))
        held = pull(["review/bot", "hold"])
        gh.serve_each("api */pulls/7", pull(["review/bot"]), held)
        gh.serve_each("pr merge", TIMEOUT)
        out = execute(env, check=True, ENABLE_DELAY="0")
        assert out.stdout.strip() == "held"
        assert merges(gh) == [ENABLE]

    def test_retries_an_empty_read(
        self, gh: FakeGH, env: dict[str, str], run: Run
    ) -> None:
        """Should decide from the retry when GitHub answers the read with nothing."""
        env["GH_API_RETRY_DELAY"] = "0"
        gh.fail("api */pulls/7", "unexpected end of JSON input")
        decision, _ = run(pull(["review/bot"]))
        assert decision == "enabled"


def review(
    login: str, state: str, *, kind: str = "User", commit: str = "head7"
) -> dict[str, Any]:
    return {"user": {"login": login, "type": kind}, "state": state, "commit_id": commit}


@pytest.fixture
def reviewed(gh: FakeGH) -> Callable[..., None]:
    """Serves the reviews of pull request 7. emilbon99 and pjdotson are maintainers."""
    gh.serve("api graphql", queue(None))
    access = {"emilbon99": "write", "pjdotson": "admin", "outsider": "read"}
    for login, permission in access.items():
        gh.serve(f"api */collaborators/{login}/permission", {"permission": permission})

    def reviewed(*reviews: dict[str, Any]) -> None:
        gh.serve("api */pulls/7/reviews*", list(reviews))

    return reviewed


def human(author: str = BOT, **kwargs: Any) -> dict[str, Any]:
    return pull(["review/human"], author=author, **kwargs)


class TestApproval:
    @pytest.mark.parametrize("approver", ["emilbon99", "pjdotson"])
    def test_turns_on_for_an_approved_bot_pull_request(
        self, run: Run, reviewed: Callable[..., None], approver: str
    ) -> None:
        """Should turn auto-merge on for a review/human pull request that the bot
        opened and a maintainer approved."""
        reviewed(
            review("sedosaur[bot]", "COMMENTED", kind="Bot"),
            review(approver, "APPROVED"),
        )
        decision, calls = run(human())
        assert decision == "enabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --auto --squash"]

    def test_turns_on_for_an_approved_dependabot_pull_request(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn auto-merge on for a review/human pull request that Dependabot
        opened and a maintainer approved."""
        reviewed(review("pjdotson", "APPROVED"))
        decision, calls = run(human(DEPENDABOT))
        assert decision == "enabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --auto --squash"]

    def test_leaves_a_dependabot_workflow_update_to_a_person(
        self, gh: FakeGH, env: dict[str, str], reviewed: Callable[..., None]
    ) -> None:
        """Should succeed with a notice when GitHub refuses auto-merge on an approved
        Dependabot pull request that changes a workflow."""
        reviewed(review("pjdotson", "APPROVED"))
        gh.serve("api */pulls/7", human(DEPENDABOT))
        gh.fail("pr merge", "GraphQL: refused without `workflows` permission")
        out = execute(env)
        assert out.returncode == 0
        assert out.stdout.strip() == (
            "::notice::unchanged: a person queues an update of a workflow"
        )

    def test_leaves_a_dependabot_pull_request_without_an_approval(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should not turn auto-merge on when nobody approved the head."""
        reviewed(review("pjdotson", "APPROVED", commit="old"))
        assert run(human(DEPENDABOT)) == ("unchanged", [])

    def test_turns_off_after_dependabot_pushes(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn off its own auto-merge when Dependabot pushes a new head."""
        reviewed(review("pjdotson", "APPROVED", commit="old"))
        decision, calls = run(human(DEPENDABOT, enabled_by=BOT))
        assert decision == "disabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]

    def test_counts_only_reviews_of_the_head(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn auto-merge on when a maintainer approves the head after a
        request for changes on an older commit."""
        reviewed(
            review("pjdotson", "CHANGES_REQUESTED", commit="old"),
            review("emilbon99", "APPROVED"),
        )
        decision, _ = run(human())
        assert decision == "enabled"

    def test_turns_off_its_own_auto_merge_after_a_push(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn off its own auto-merge when the approval is of an older
        commit."""
        reviewed(review("emilbon99", "APPROVED", commit="old"))
        decision, calls = run(human(enabled_by=BOT))
        assert decision == "disabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]

    def test_counts_the_last_verdict_of_each_maintainer(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn auto-merge on once a maintainer approves after requesting
        changes."""
        reviewed(
            review("emilbon99", "CHANGES_REQUESTED"),
            review("emilbon99", "COMMENTED"),
            review("emilbon99", "APPROVED"),
        )
        decision, _ = run(human())
        assert decision == "enabled"

    @pytest.mark.parametrize(
        "reviews",
        [
            [],
            [review("emilbon99", "COMMENTED")],
            [review("emilbon99", "APPROVED", commit="old")],
            [review("outsider", "APPROVED")],
            [review("sedosaur[bot]", "APPROVED", kind="Bot")],
            [review("emilbon99", "APPROVED"), review("emilbon99", "CHANGES_REQUESTED")],
            [review("emilbon99", "APPROVED"), review("pjdotson", "CHANGES_REQUESTED")],
        ],
    )
    def test_never_turns_on_without_an_approval(
        self, run: Run, reviewed: Callable[..., None], reviews: list[dict[str, Any]]
    ) -> None:
        """Should leave auto-merge off for a bot review/human pull request that no
        maintainer approved, or that a maintainer's last review blocks."""
        reviewed(*reviews)
        decision, calls = run(human())
        assert decision == "unchanged"
        assert calls == []

    def test_turns_off_its_own_auto_merge_without_an_approval(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn off its own auto-merge once a maintainer requests changes."""
        reviewed(review("emilbon99", "CHANGES_REQUESTED"))
        decision, calls = run(human(enabled_by=BOT))
        assert decision == "disabled"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]

    def test_dequeues_when_a_maintainer_requests_changes(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should remove a queued bot pull request from the merge queue once a
        maintainer requests changes."""
        reviewed(review("emilbon99", "CHANGES_REQUESTED"))
        gh.serve("api graphql", queue(2))
        decision, calls = run(human())
        assert decision == "disabled: removed from the merge queue"
        assert calls == []
        assert dequeued(gh)

    def test_dequeues_after_a_request_for_changes_on_an_older_commit(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should remove a hand-queued bot pull request whose maintainer's last review,
        of an older commit, requests changes."""
        reviewed(review("emilbon99", "CHANGES_REQUESTED", commit="old"))
        gh.serve("api graphql", queue(2))
        decision, _ = run(human())
        assert decision == "disabled: removed from the merge queue"
        assert dequeued(gh)

    def test_dequeues_its_own_auto_merge_once_the_approval_is_gone(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn off its own auto-merge and remove the pull request from the
        merge queue after a push past the approval."""
        reviewed(review("emilbon99", "APPROVED", commit="old"))
        gh.serve("api graphql", queue(2))
        decision, calls = run(human(enabled_by=BOT))
        assert decision == "disabled: removed from the merge queue"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]
        assert dequeued(gh)

    @pytest.mark.parametrize(
        "reviews",
        [
            [],
            [review("emilbon99", "APPROVED", commit="old")],
            [review("outsider", "CHANGES_REQUESTED")],
        ],
    )
    def test_leaves_a_hand_queued_pull_request(
        self,
        gh: FakeGH,
        run: Run,
        reviewed: Callable[..., None],
        reviews: list[dict[str, Any]],
    ) -> None:
        """Should leave a bot pull request that a maintainer queued by hand when no
        maintainer's last review requests changes."""
        reviewed(*reviews)
        gh.serve("api graphql", queue(2))
        decision, calls = run(human())
        assert decision == "unchanged"
        assert calls == []
        assert not read_queue(gh)

    def test_keeps_a_person_auto_merge_on_a_bot_pull_request(
        self, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should keep auto-merge that a person turned on for an unapproved bot pull
        request."""
        reviewed()
        decision, calls = run(human(enabled_by="emilbon99"))
        assert decision == "unchanged"
        assert calls == []

    def test_leaves_an_approved_queued_pull_request(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should not read the queue of a bot pull request whose head is approved."""
        reviewed(review("emilbon99", "APPROVED"))
        gh.serve("api graphql", queue(2))
        decision, calls = run(human(enabled_by=BOT))
        assert decision == "unchanged"
        assert calls == []
        assert not read_queue(gh)

    def test_leaves_a_queued_person_pull_request(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should leave a queued review/human pull request that a person opened."""
        reviewed(review("pjdotson", "CHANGES_REQUESTED"))
        gh.serve("api graphql", queue(2))
        decision, calls = run(pull(["review/human"]))
        assert decision == "unchanged"
        assert calls == []
        assert not dequeued(gh)

    def test_leaves_an_approved_person_pull_request(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should leave a review/human pull request that a person opened for its
        author to queue, and not read its reviews."""
        reviewed(review("pjdotson", "APPROVED"))
        decision, calls = run(pull(["review/human"]))
        assert decision == "unchanged"
        assert calls == []
        assert not any("/reviews" in c[1] for c in gh.calls())

    @pytest.mark.parametrize("pr", [human(draft=True), human(base="feature")])
    def test_never_turns_on_for_others(
        self, run: Run, reviewed: Callable[..., None], pr: dict[str, Any]
    ) -> None:
        """Should keep the draft and base rules for an approved pull request."""
        reviewed(review("emilbon99", "APPROVED"))
        _, calls = run(pr)
        assert calls == []

    def test_never_turns_on_for_a_stacked_pull_request(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should keep the stack rule for an approved pull request."""
        reviewed(review("emilbon99", "APPROVED"))
        gh.serve("api graphql", queue(None, stacked=True))
        _, calls = run(human())
        assert calls == []

    def test_holds_an_approved_pull_request(
        self, gh: FakeGH, run: Run, reviewed: Callable[..., None]
    ) -> None:
        """Should turn off auto-merge for an approved bot pull request labeled hold."""
        gh.serve("api graphql", queue(None))
        reviewed(review("emilbon99", "APPROVED"))
        pr = pull(["review/human", "hold"], author=BOT, enabled_by=BOT)
        decision, calls = run(pr)
        assert decision == "held"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]

    def test_fails_when_the_reviews_cannot_be_read(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should fail, not turn auto-merge off, when GitHub rejects the review read."""
        gh.serve("pr merge")
        gh.serve("api graphql", queue(None))
        gh.serve("api */pulls/7", human(enabled_by=BOT))
        gh.fail("api */pulls/7/reviews*", "HTTP 404: Not Found")
        out = execute(env)
        assert out.returncode != 0
        assert merges(gh) == []


def queue(position: int | None, *, stacked: bool = False) -> dict[str, Any]:
    """The GraphQL answer for the merge queue entry and the stack of pull request 7."""
    entry = None if position is None else {"position": position}
    stack = {"id": "PRS_1"} if stacked else None
    pull = {"id": "PR_7", "mergeQueueEntry": entry, "stack": stack}
    return {"data": {"repository": {"pullRequest": pull}}}


def read_queue(gh: FakeGH) -> bool:
    return any("mergeQueueEntry" in " ".join(c) for c in gh.calls())


def dequeued(gh: FakeGH) -> bool:
    return any("dequeuePullRequest" in " ".join(c) for c in gh.calls())


class TestHold:
    @pytest.mark.parametrize("enabled_by", [BOT, "emilbon99"])
    def test_turns_off_any_auto_merge_and_dequeues(
        self, gh: FakeGH, run: Run, enabled_by: str
    ) -> None:
        """Should turn off auto-merge, whoever turned it on, and remove a held pull
        request from the merge queue."""
        gh.serve("api graphql", queue(3))
        decision, calls = run(pull(["review/bot", "hold"], enabled_by=enabled_by))
        assert decision == "held: removed from the merge queue"
        assert calls == ["pr merge 7 --repo synnaxlabs/synnax --disable-auto"]
        assert dequeued(gh)

    def test_never_turns_on_for_a_held_pull_request(self, gh: FakeGH, run: Run) -> None:
        """Should leave auto-merge off for a held review/bot pull request."""
        gh.serve("api graphql", queue(None))
        decision, calls = run(pull(["review/bot", "hold"]))
        assert decision == "held"
        assert calls == []
        assert not dequeued(gh)

    def test_dequeues_a_held_stacked_pull_request(self, gh: FakeGH, run: Run) -> None:
        """Should remove a held pull request in a stack from the merge queue."""
        gh.serve("api graphql", queue(1, stacked=True))
        decision, _ = run(pull(["review/bot", "hold"]))
        assert decision == "held: removed from the merge queue"
        assert dequeued(gh)

    def test_reads_the_queue_after_a_failed_dequeue_that_landed(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should go on when a failed dequeue still removed the pull request."""
        gh.serve("pr merge")
        gh.serve("api */pulls/7", pull(["review/bot", "hold"], enabled_by=BOT))
        gh.serve_each(
            "api graphql", queue(3), FakeGH.failure("dequeue failed"), queue(None)
        )
        out = execute(env, check=True, DEQUEUE_DELAY="0")
        assert out.stdout.strip() == "held: removed from the merge queue"
        disable = ["pr", "merge", "7", "--repo", "synnaxlabs/synnax", "--disable-auto"]
        assert merges(gh) == [disable]

    def test_retries_a_failed_dequeue(self, gh: FakeGH, env: dict[str, str]) -> None:
        """Should send the dequeue again while the pull request stays queued."""
        gh.serve("pr merge")
        gh.serve("api */pulls/7", pull(["review/bot", "hold"]))
        gh.serve_each(
            "api graphql",
            queue(3),
            FakeGH.failure("dequeue failed"),
            queue(3),
            {"data": {}},
        )
        out = execute(env, check=True, DEQUEUE_DELAY="0")
        assert out.stdout.strip() == "held: removed from the merge queue"
        assert dequeued(gh)

    def test_fails_and_keeps_auto_merge_after_three_failed_dequeues(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should exit 1 and leave auto-merge on when the pull request stays queued."""
        gh.serve("pr merge")
        gh.serve("api */pulls/7", pull(["review/bot", "hold"], enabled_by=BOT))
        failed = FakeGH.failure("dequeue failed")
        answers = [queue(3), failed] * 3
        gh.serve_each("api graphql", *answers, queue(3))
        out = execute(env, DEQUEUE_DELAY="0")
        assert out.returncode == 1
        assert "could not remove" in out.stderr
        assert merges(gh) == []
