#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import subprocess
from pathlib import Path

import pytest
from scripts_common import FakeGH

SCRIPT = Path(__file__).resolve().parents[1] / "sticky_comment.sh"
LIST = "api *comments[?]per_page=100"
CREATE = "api repos/a/b/issues/7/comments"
UPDATE = "api repos/a/b/issues/comments/*"
MARKER = "<!-- Sticky Pull Request Commentpreview/docs -->"
BOT = "github-actions[bot]"


@pytest.fixture
def gh(tmp_path: Path) -> FakeGH:
    gh = FakeGH(tmp_path)
    gh.serve(CREATE)
    gh.serve(UPDATE)
    return gh


def comment(id: int, body: str, login: str = BOT) -> dict[str, object]:
    return {"id": id, "user": {"login": login}, "body": body}


def run(gh: FakeGH, **extra: str) -> subprocess.CompletedProcess[str]:
    env = {
        **os.environ,
        "PATH": f"{gh.bin_dir}:{os.environ['PATH']}",
        "GH_API_RETRY_DELAY": "0",
        "GITHUB_REPOSITORY": "a/b",
        "PR": "7",
        "HEADER": "preview/docs",
        "MESSAGE": "### Docs preview\n\nhttps://x.test\n",
        **extra,
    }
    return subprocess.run([str(SCRIPT)], env=env, capture_output=True, text=True)


def writes(gh: FakeGH) -> list[tuple[str, str, dict[str, str]]]:
    return [
        (args[1], args[args.index("-X") + 1], json.loads(body))
        for args, body in zip(gh.calls(), gh.inputs(), strict=True)
        if body is not None
    ]


BODY = {"body": f"### Docs preview\n\nhttps://x.test\n{MARKER}"}


class TestStickyComment:
    def test_updates_the_existing_comment(self, gh: FakeGH) -> None:
        """Should patch the bot comment with the marker on a later page."""
        gh.serve(
            LIST,
            [comment(1, f"old\n{MARKER}", login="someone"), comment(2, "other")],
            [comment(3, f"old\n{MARKER}"), comment(4, f"newer\n{MARKER}")],
        )
        result = run(gh)
        assert result.returncode == 0, result.stderr
        assert writes(gh) == [("repos/a/b/issues/comments/3", "PATCH", BODY)]
        assert "--paginate" in gh.calls()[0]

    def test_ignores_the_marker_of_another_header(self, gh: FakeGH) -> None:
        """Should create a comment when only another header's comment exists."""
        other = "<!-- Sticky Pull Request Commentpreview -->"
        gh.serve(LIST, [comment(1, f"old\n{other}")])
        result = run(gh)
        assert result.returncode == 0, result.stderr
        assert writes(gh) == [("repos/a/b/issues/7/comments", "POST", BODY)]

    def test_creates_a_comment(self, gh: FakeGH) -> None:
        """Should post a comment with the marker when none exists."""
        gh.serve(LIST, [])
        result = run(gh)
        assert result.returncode == 0, result.stderr
        assert writes(gh) == [("repos/a/b/issues/7/comments", "POST", BODY)]

    def test_only_update_skips_a_missing_comment(self, gh: FakeGH) -> None:
        """Should write nothing when only_update is set and no comment exists."""
        gh.serve(LIST, [comment(1, "unrelated")])
        result = run(gh, ONLY_UPDATE="true")
        assert result.returncode == 0, result.stderr
        assert writes(gh) == []
        assert "No comment" in result.stdout

    def test_only_update_updates_an_existing_comment(self, gh: FakeGH) -> None:
        """Should still patch the comment when only_update is set."""
        gh.serve(LIST, [comment(5, f"old\n{MARKER}")])
        result = run(gh, ONLY_UPDATE="true")
        assert result.returncode == 0, result.stderr
        assert writes(gh) == [("repos/a/b/issues/comments/5", "PATCH", BODY)]

    def test_retries_a_server_error(self, gh: FakeGH) -> None:
        """Should retry the lookup and the update after an HTTP 5xx."""
        gh.serve(LIST, [comment(5, f"old\n{MARKER}")])
        gh.fail(LIST, "gh: Server Error (HTTP 502)")
        gh.fail(UPDATE, "gh: Server Error (HTTP 500)")
        result = run(gh)
        assert result.returncode == 0, result.stderr
        patch = ("repos/a/b/issues/comments/5", "PATCH", BODY)
        assert writes(gh) == [patch, patch]
        assert len(gh.calls()) == 4

    def test_fails_on_a_rejected_write(self, gh: FakeGH) -> None:
        """Should fail at once when GitHub rejects the comment."""
        gh.serve(LIST, [])
        gh.fail(CREATE, "gh: Forbidden (HTTP 403)")
        result = run(gh)
        assert result.returncode == 1
        assert "HTTP 403" in result.stderr
        assert len(gh.calls()) == 2
