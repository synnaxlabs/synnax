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

SCRIPT = Path(__file__).resolve().parents[1] / "review_comments.sh"
SINCE = "2026-01-01T00:00:00Z"


def comment(login: str, kind: str = "User") -> dict[str, Any]:
    return {
        "user": {"login": login, "type": kind},
        "path": "a.go",
        "body": "Rename x.",
        "html_url": f"https://github.com/synnaxlabs/synnax/pull/7#{login}",
    }


class Harness:
    """A fake gh serving pages of the review comments of the repository."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = stub_env(self.gh.bin_dir, GITHUB_REPOSITORY="synnaxlabs/synnax")

    def permission(self, login: str, permission: str) -> None:
        self.gh.serve(
            f"api */collaborators/{login}/permission", {"permission": permission}
        )

    def pages(self, *pages: list[dict[str, Any]]) -> None:
        self.gh.serve("api */pulls/comments*", *pages)

    def execute(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT), SINCE], env=self.env, capture_output=True, text=True
        )

    def run(self) -> list[str]:
        """Runs the script and returns the author of each comment it prints."""
        result = self.execute()
        assert result.returncode == 0, result.stderr
        return [json.loads(line)["author"] for line in result.stdout.splitlines()]


@pytest.fixture
def gh(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestReviewComments:
    """Prints the review comments of people with write access and of Sedosaur."""

    def test_should_print_nothing_without_comments(self, gh: Harness) -> None:
        gh.pages([])
        assert gh.run() == []

    def test_should_print_writers_and_sedosaur_of_every_page(self, gh: Harness) -> None:
        gh.permission("writer", "write")
        gh.permission("reader", "read")
        gh.permission("sedosaur", "read")
        gh.pages(
            [comment("writer"), comment("reader"), comment("sedosaur")],
            [comment("sedosaur[bot]", "Bot"), comment("other[bot]", "Bot")],
        )
        assert gh.run() == ["writer", "sedosaur[bot]"]
        assert f"since={SINCE}" in gh.gh.calls()[0][1]

    def test_should_print_nothing_when_a_permission_cannot_be_read(
        self, gh: Harness
    ) -> None:
        gh.gh.fail("api */collaborators/other/permission", "HTTP 403")
        gh.pages([comment("sedosaur[bot]", "Bot"), comment("other")])
        result = gh.execute()
        assert result.returncode != 0
        assert result.stdout == ""
