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

SCRIPT = Path(__file__).resolve().parents[1] / "update_behind.sh"
BRANCH = "release/0.62"


def pull(number: int, *, auto_merge: bool = True) -> dict[str, Any]:
    return {
        "number": number,
        "head": {"sha": f"head{number}"},
        "auto_merge": {"enabled_by": {"login": "bot"}} if auto_merge else None,
    }


def stack(stack: dict[str, Any] | None) -> dict[str, Any]:
    """The GraphQL answer for the stack of a pull request."""
    return {"data": {"repository": {"pullRequest": {"stack": stack}}}}


@pytest.fixture
def gh(tmp_path: Path) -> FakeGH:
    gh = FakeGH(tmp_path)
    gh.serve("api */update-branch")
    gh.serve("api graphql", stack(None))
    return gh


@pytest.fixture
def env(gh: FakeGH) -> dict[str, str]:
    return {
        **os.environ,
        "PATH": f"{gh.bin_dir}:{os.environ['PATH']}",
        "GITHUB_REPOSITORY": "synnaxlabs/synnax",
        "GH_API_RETRY_DELAY": "0",
    }


def run(env: dict[str, str], *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [str(SCRIPT), BRANCH, *args], env=env, capture_output=True, text=True
    )


def updates(gh: FakeGH) -> list[list[str]]:
    return [c for c in gh.calls() if c[1].endswith("/update-branch")]


class TestUpdateBehind:
    def test_updates_a_behind_auto_merge_pull_request(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should update a behind pull request with auto-merge on, pinned to the head it
        read."""
        gh.serve("api */pulls", [pull(7)])
        gh.serve("api */compare/*", {"behind_by": 1})
        out = run(env)
        assert out.returncode == 0
        assert out.stdout == "#7 updated\n"
        assert updates(gh) == [
            [
                "api",
                "repos/synnaxlabs/synnax/pulls/7/update-branch",
                "-X",
                "PUT",
                "-f",
                "expected_head_sha=head7",
            ]
        ]

    def test_lists_open_pull_requests_into_the_branch(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should read only open pull requests whose base is the branch, and compare
        each head with the branch."""
        gh.serve("api */pulls", [pull(7)])
        gh.serve("api */compare/*", {"behind_by": 1})
        run(env)
        listed, _, compared = gh.calls()[:3]
        assert f"base={BRANCH}" in listed
        assert "state=open" in listed
        assert "--paginate" in listed
        assert compared[1] == f"repos/synnaxlabs/synnax/compare/{BRANCH}...head7"

    def test_leaves_an_up_to_date_pull_request(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should not update a pull request that is not behind."""
        gh.serve("api */pulls", [pull(7)])
        gh.serve("api */compare/*", {"behind_by": 0})
        out = run(env)
        assert out.stdout == "#7 unchanged: the pull request is up to date\n"
        assert updates(gh) == []

    def test_skips_a_pull_request_without_auto_merge(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should leave a pull request without auto-merge to its author."""
        gh.serve("api */pulls", [pull(7, auto_merge=False)])
        out = run(env)
        assert out.returncode == 0
        assert out.stdout == ""
        assert len(gh.calls()) == 1

    def test_skips_a_stacked_pull_request(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should not update a pull request in a stack."""
        gh.serve("api */pulls", [pull(7)])
        gh.serve("api graphql", stack({"id": "PRS_1"}))
        out = run(env)
        assert out.stdout == "#7 unchanged: the pull request is in a stack\n"
        assert updates(gh) == []

    def test_skips_a_conflict_and_updates_the_rest(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should log a pull request that conflicts with its base and still update the
        others."""
        gh.serve("api */pulls", [pull(7), pull(8)])
        gh.serve("api */compare/*", {"behind_by": 2})
        gh.fail(
            "api */pulls/7/update-branch",
            "gh: merge conflict between base and head (HTTP 422)",
        )
        out = run(env)
        assert out.returncode == 0
        assert out.stdout == (
            f"#7 unchanged: the pull request conflicts with {BRANCH}\n#8 updated\n"
        )

    def test_fails_after_the_rest_when_an_update_fails(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should update the other pull requests, then fail, when an update fails for a
        reason other than a conflict."""
        gh.serve("api */pulls", [pull(7), pull(8)])
        gh.serve("api */compare/*", {"behind_by": 1})
        gh.fail(
            "api */pulls/7/update-branch",
            "gh: expected head sha didn't match current head ref. (HTTP 422)",
        )
        out = run(env)
        assert out.returncode != 0
        assert out.stdout == "#7 failed\n#8 updated\n"
        assert "expected head sha" in out.stderr

    @pytest.mark.parametrize("read", ["api graphql", "api */compare/*"])
    def test_fails_after_the_rest_when_a_read_fails(
        self, gh: FakeGH, env: dict[str, str], read: str
    ) -> None:
        """Should update the other pull requests, then fail, when GitHub rejects the
        read of the stack or the comparison of one."""
        gh.serve("api */pulls", [pull(7), pull(8)])
        gh.serve("api */compare/*", {"behind_by": 1})
        gh.fail(read, "gh: Bad credentials (HTTP 401)")
        out = run(env)
        assert out.returncode != 0
        assert out.stdout == "#7 failed\n#8 updated\n"
        assert "Bad credentials" in out.stderr

    def test_does_nothing_without_pull_requests(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should succeed when no pull request targets the branch."""
        gh.serve("api */pulls", [])
        out = run(env)
        assert out.returncode == 0
        assert out.stdout == ""

    def test_checks_only_the_given_pull_request(
        self, gh: FakeGH, env: dict[str, str]
    ) -> None:
        """Should update only the given pull request when a number is passed."""
        gh.serve("api */pulls", [pull(7), pull(8)])
        gh.serve("api */compare/*", {"behind_by": 1})
        out = run(env, "8")
        assert out.returncode == 0
        assert out.stdout == "#8 updated\n"
        assert [c[1] for c in updates(gh)] == [
            "repos/synnaxlabs/synnax/pulls/8/update-branch"
        ]
