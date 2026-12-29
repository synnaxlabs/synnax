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
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH, stub_env

SCRIPT = Path(__file__).resolve().parents[1] / "review_bodies.sh"


SUBMITTED = "2026-01-01T00:00:00Z"


def review(
    id: int,
    body: str = "1. A bug.",
    login: str = "someone",
    kind: str = "User",
    state: str = "COMMENTED",
    edited: str | None = None,
) -> dict[str, Any]:
    return {
        "databaseId": id,
        "author": {"login": login, "__typename": kind},
        "state": state,
        "body": body,
        "submittedAt": SUBMITTED,
        "lastEditedAt": edited,
        "url": f"https://github.com/synnaxlabs/synnax/pull/7#review-{id}",
    }


def comment(
    body: str, kind: str = "Bot", at: str = "2026-01-02T00:00:00Z"
) -> dict[str, Any]:
    return {
        "user": {"login": "synnax-claude-code[bot]", "type": kind},
        "body": body,
        "created_at": at,
    }


class Harness:
    """A fake gh serving one pull request, its reviews, and its comments."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = stub_env(self.gh.bin_dir, GITHUB_REPOSITORY="synnaxlabs/synnax")
        self.reviews()
        self.comments()
        self.permission("someone", "write")

    def permission(self, login: str, permission: str) -> None:
        self.gh.serve(
            f"api */collaborators/{login}/permission", {"permission": permission}
        )

    def reviews(self, *reviews: dict[str, Any]) -> None:
        pull = {"author": {"login": "agent"}, "reviews": {"nodes": list(reviews)}}
        self.gh.serve("api graphql", {"data": {"repository": {"pullRequest": pull}}})

    def comments(self, *comments: dict[str, Any]) -> None:
        self.gh.serve("api */comments*", list(comments))

    def execute(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), "7"], env=self.env, capture_output=True, text=True
        )

    def records(self) -> list[dict[str, Any]]:
        """Runs the script and returns the reviews it prints."""
        result = self.execute()
        assert result.returncode == 0, result.stderr
        return [json.loads(line) for line in result.stdout.splitlines()]

    def run(self) -> list[int]:
        return [r["id"] for r in self.records()]


@pytest.fixture
def gh(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestReviewBodies:
    """Prints the review bodies from people that need action."""

    def test_should_print_nothing_without_reviews(self, gh: Harness) -> None:
        assert gh.run() == []

    def test_should_print_a_body_from_a_person(self, gh: Harness) -> None:
        gh.reviews(review(1), review(2, state="CHANGES_REQUESTED"))
        assert gh.run() == [1, 2]

    def test_should_print_an_approval_with_a_body(self, gh: Harness) -> None:
        gh.reviews(review(1, state="APPROVED", body="nit: rename x"))
        assert gh.run() == [1]

    def test_should_print_the_fields_of_the_review(self, gh: Harness) -> None:
        gh.reviews(review(1))
        assert gh.records() == [
            {
                "id": 1,
                "author": "someone",
                "state": "COMMENTED",
                "changed": SUBMITTED,
                "url": "https://github.com/synnaxlabs/synnax/pull/7#review-1",
                "body": "1. A bug.",
            }
        ]

    @pytest.mark.parametrize(
        "skipped",
        [
            review(1, body=""),
            review(1, body=" \n "),
            review(1, kind="Bot", login="sedosaur"),
            review(1, login="agent"),
            review(1, state="APPROVED", body=""),
            review(1, state="APPROVED", body=" \n "),
            review(1, state="DISMISSED"),
        ],
    )
    def test_should_skip_a_review_that_needs_no_action(
        self, gh: Harness, skipped: dict[str, Any]
    ) -> None:
        gh.reviews(skipped)
        assert gh.run() == []

    @pytest.mark.parametrize(
        ("permission", "expected"),
        [("admin", [1, 2]), ("write", [1, 2]), ("read", [1]), ("none", [1])],
    )
    def test_should_print_only_bodies_from_people_with_write_access(
        self, gh: Harness, permission: str, expected: list[int]
    ) -> None:
        gh.permission("other", permission)
        gh.reviews(review(1), review(2, login="other"))
        assert gh.run() == expected

    def test_should_skip_a_person_github_does_not_know(self, gh: Harness) -> None:
        gh.gh.fail("api */collaborators/other/permission", "gh: Not Found (HTTP 404)")
        gh.reviews(review(1), review(2, login="other"))
        assert gh.run() == [1]

    def test_should_print_nothing_when_a_permission_cannot_be_read(
        self, gh: Harness
    ) -> None:
        gh.gh.fail("api */collaborators/other/permission", "HTTP 403")
        gh.reviews(review(1), review(2, login="other"))
        result = gh.execute()
        assert result.returncode != 0
        assert result.stdout == ""

    def test_should_skip_a_person_named_like_sedosaur(self, gh: Harness) -> None:
        gh.permission("sedosaur", "read")
        gh.reviews(review(1, login="sedosaur"))
        assert gh.run() == []

    def test_should_skip_a_review_an_agent_answered(self, gh: Harness) -> None:
        gh.reviews(review(1), review(2), review(3))
        gh.comments(
            comment(
                f"<!-- agent:outside-diff -->\n<!-- agent:review 1 {SUBMITTED} -->\n"
            ),
            comment(f"Fixed.\n<!-- agent:review 3 {SUBMITTED} -->"),
        )
        assert gh.run() == [2]

    def test_should_ignore_an_answer_from_a_person(self, gh: Harness) -> None:
        gh.reviews(review(1))
        gh.comments(comment(f"<!-- agent:review 1 {SUBMITTED} -->", kind="User"))
        assert gh.run() == [1]

    def test_should_print_a_body_edited_after_the_answer(self, gh: Harness) -> None:
        gh.reviews(review(1, edited="2026-01-03T00:00:00Z"))
        gh.comments(comment(f"<!-- agent:review 1 {SUBMITTED} -->"))
        assert gh.run() == [1]

    def test_should_print_a_body_edited_while_the_agent_worked(
        self, gh: Harness
    ) -> None:
        gh.reviews(review(1, edited="2026-01-01T12:00:00Z"))
        gh.comments(
            comment(f"<!-- agent:review 1 {SUBMITTED} -->", at="2026-01-02T00:00:00Z")
        )
        assert gh.run() == [1]

    def test_should_skip_a_body_answered_at_its_last_edit(self, gh: Harness) -> None:
        gh.reviews(review(1, edited="2026-01-01T12:00:00Z"))
        gh.comments(comment("<!-- agent:review 1 2026-01-01T12:00:00Z -->"))
        assert gh.run() == []

    def test_should_ignore_a_marker_without_a_time(self, gh: Harness) -> None:
        gh.reviews(review(1))
        gh.comments(comment("<!-- agent:review 1 -->"))
        assert gh.run() == [1]
