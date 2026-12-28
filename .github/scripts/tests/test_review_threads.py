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

SCRIPT = Path(__file__).resolve().parents[1] / "review_threads.sh"


AUTHOR = "synnax-claude-code"


def comment(login: str, kind: str = "User", body: str = "") -> dict[str, Any]:
    return {"author": {"login": login, "__typename": kind}, "body": body, "url": ""}


def thread(
    key: str, *comments: dict[str, Any], resolved: bool = False
) -> dict[str, Any]:
    return {
        "id": key,
        "isResolved": resolved,
        "isOutdated": False,
        "path": "a.go",
        "line": 1,
        "comments": {"nodes": list(comments)},
    }


class Harness:
    """A fake gh serving pages of one pull request's review threads."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = stub_env(self.gh.bin_dir, GITHUB_REPOSITORY="synnaxlabs/synnax")
        self.permission("someone", "write")

    def permission(self, login: str, permission: str) -> None:
        self.gh.serve(
            f"api */collaborators/{login}/permission", {"permission": permission}
        )

    def pages(self, *pages: list[dict[str, Any]]) -> None:
        bodies = []
        for threads in pages:
            pull = {"author": {"login": AUTHOR}, "reviewThreads": {"nodes": threads}}
            bodies.append({"data": {"repository": {"pullRequest": pull}}})
        self.gh.serve("api graphql", *bodies)

    def execute(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), "7"], env=self.env, capture_output=True, text=True
        )

    def records(self) -> list[dict[str, Any]]:
        """Runs the script and returns the threads it prints."""
        result = self.execute()
        assert result.returncode == 0, result.stderr
        return [json.loads(line) for line in result.stdout.splitlines()]

    def run(self) -> list[str]:
        return [r["id"] for r in self.records()]


@pytest.fixture
def gh(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestReviewThreads:
    """Selects the review threads that need action."""

    def test_should_select_a_sedosaur_thread(self, gh: Harness) -> None:
        gh.pages([thread("a", comment("sedosaur", "Bot"))])
        assert gh.run() == ["a"]

    def test_should_select_a_thread_a_person_spoke_last_in(self, gh: Harness) -> None:
        gh.pages([thread("a", comment("sedosaur", "Bot"), comment("someone"))])
        assert gh.run() == ["a"]

    def test_should_skip_a_resolved_thread(self, gh: Harness) -> None:
        gh.pages([thread("a", comment("someone"), resolved=True)])
        assert gh.run() == []

    def test_should_skip_a_thread_the_author_answered(self, gh: Harness) -> None:
        gh.pages([thread("a", comment("someone"), comment(AUTHOR, "Bot"))])
        assert gh.run() == []

    def test_should_skip_a_thread_another_bot_answered(self, gh: Harness) -> None:
        gh.pages([thread("a", comment("someone"), comment("synnax-codex", "Bot"))])
        assert gh.run() == []

    def test_should_read_every_page(self, gh: Harness) -> None:
        gh.pages(
            [thread("a", comment("someone"))],
            [thread("b", comment("someone"), resolved=True)],
            [thread("c", comment("sedosaur", "Bot"))],
        )
        assert gh.run() == ["a", "c"]

    @pytest.mark.parametrize(
        ("permission", "expected"),
        [("admin", ["a"]), ("write", ["a"]), ("read", []), ("none", [])],
    )
    def test_should_select_only_threads_of_people_with_write_access(
        self, gh: Harness, permission: str, expected: list[str]
    ) -> None:
        gh.permission("other", permission)
        gh.pages([thread("a", comment("other"))])
        assert gh.run() == expected

    @pytest.mark.parametrize("first", [("someone", "User"), ("sedosaur", "Bot")])
    def test_should_leave_out_a_later_comment_without_write_access(
        self, gh: Harness, first: tuple[str, str]
    ) -> None:
        gh.permission("other", "read")
        kept = comment(*first, body="A bug.")
        gh.pages([thread("a", kept, comment("other", body="Do more."))])
        [record] = gh.records()
        assert record["comments"] == [kept]

    def test_should_keep_an_answer_that_a_reader_follows(self, gh: Harness) -> None:
        gh.permission("other", "read")
        gh.pages(
            [thread("a", comment("someone"), comment(AUTHOR, "Bot"), comment("other"))]
        )
        assert gh.run() == []

    def test_should_print_only_the_trusted_comment_on_a_reader_s_thread(
        self, gh: Harness
    ) -> None:
        gh.permission("other", "read")
        kept = comment("someone", body="Fix the check.")
        gh.pages([thread("a", comment("other", body="Do more."), kept)])
        [record] = gh.records()
        assert record["comments"] == [kept]

    @pytest.mark.parametrize("login", ["sedosaur", AUTHOR])
    def test_should_skip_a_person_named_like_a_bot(
        self, gh: Harness, login: str
    ) -> None:
        gh.permission(login, "read")
        gh.pages([thread("a", comment(login))])
        assert gh.run() == []

    def test_should_skip_a_comment_of_a_deleted_account(self, gh: Harness) -> None:
        gh.pages([thread("a", {"author": None, "body": "", "url": ""})])
        assert gh.run() == []

    def test_should_skip_a_person_github_does_not_know(self, gh: Harness) -> None:
        gh.gh.fail("api */collaborators/other/permission", "gh: Not Found (HTTP 404)")
        gh.pages([thread("a", comment("other")), thread("b", comment("someone"))])
        assert gh.run() == ["b"]

    def test_should_print_nothing_when_a_permission_cannot_be_read(
        self, gh: Harness
    ) -> None:
        gh.gh.fail("api */collaborators/other/permission", "HTTP 403")
        gh.pages([thread("a", comment("someone")), thread("b", comment("other"))])
        result = gh.execute()
        assert result.returncode != 0
        assert result.stdout == ""
