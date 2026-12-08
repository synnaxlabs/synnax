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

import pytest
from scripts_common import FakeGH

SCRIPT = Path(__file__).resolve().parents[1] / "sedosaur_pr.sh"
SHA = "a" * 40
UNUSED = "Could not use the input of this dispatch."
PULL = {
    "number": 7,
    "head": {"sha": "head", "repo": {"full_name": "synnaxlabs/synnax"}},
    "base": {"sha": "base", "ref": "main", "repo": {"full_name": "synnaxlabs/synnax"}},
}


class Harness:
    """A fake gh serving pull request 7."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.output = path / "output"
        self.summary = path / "summary.md"
        self.output.touch()
        self.summary.touch()
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GH_API_RETRY_DELAY": "0",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
            "GITHUB_OUTPUT": str(self.output),
            "GITHUB_STEP_SUMMARY": str(self.summary),
            "PR": "7",
            "HEAD": "",
            "BASE": "",
            "POLICY": "",
            "REPLAY": "false",
        }
        self.gh.serve("api */pulls/7", PULL)

    def run(self, **env: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT)], env=self.env | env, capture_output=True, text=True
        )

    def outputs(self) -> dict[str, str]:
        lines = self.output.read_text().splitlines()
        return dict(line.split("=", 1) for line in lines)

    def assert_refused(
        self, result: subprocess.CompletedProcess[str], why: str
    ) -> None:
        assert result.returncode == 0, result.stderr
        assert result.stdout == f"::warning::{UNUSED} {why}\n"
        assert self.summary.read_text() == f"{UNUSED} {why}\n"
        assert self.outputs() == {"refused": "true"}


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestRead:
    def test_should_write_the_pull_request(self, harness: Harness) -> None:
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.outputs() == {
            "head": "head",
            "base": "base",
            "fork": "false",
            "key": "7:main",
        }

    def test_should_keep_a_given_head_and_base(self, harness: Harness) -> None:
        sha = "b" * 40
        assert harness.run(HEAD=SHA, BASE=sha).returncode == 0
        assert harness.outputs()["head"] == SHA
        assert harness.outputs()["base"] == sha

    def test_should_fail_on_another_api_error(self, harness: Harness) -> None:
        harness.gh.fail("api */pulls/7", "gh: Forbidden (HTTP 403)")
        result = harness.run()
        assert result.returncode != 0
        assert "HTTP 403" in result.stderr
        assert harness.outputs() == {}
        assert harness.summary.read_text() == ""


class TestRefuse:
    @pytest.mark.parametrize(
        "pr",
        [
            "  - Event subscriptions are in preview and may not be enabled.",
            "",
            "0",
            "-7",
            "7.0",
            "7 ",
        ],
    )
    def test_should_refuse_a_pr_that_is_not_a_number(
        self, harness: Harness, pr: str
    ) -> None:
        result = harness.run(PR=pr)
        harness.assert_refused(result, "pr must be the number of a pull request.")
        assert harness.gh.calls() == []

    def test_should_refuse_a_pull_request_that_does_not_exist(
        self, harness: Harness
    ) -> None:
        harness.gh.fail("api */pulls/8", "gh: Not Found (HTTP 404)")
        harness.assert_refused(harness.run(PR="8"), "Pull request 8 does not exist.")

    @pytest.mark.parametrize("field", ["HEAD", "BASE"])
    def test_should_refuse_a_commit_that_is_not_a_sha(
        self, harness: Harness, field: str
    ) -> None:
        result = harness.run(**{field: "main"})
        harness.assert_refused(result, "head and base must be full commit SHAs.")

    @pytest.mark.parametrize(
        "env", [{"POLICY": "main"}, {"POLICY": "-x", "REPLAY": "true"}]
    )
    def test_should_refuse_a_wrong_policy(
        self, harness: Harness, env: dict[str, str]
    ) -> None:
        result = harness.run(**env)
        why = "policy must name a branch or commit, and only for a replay."
        harness.assert_refused(result, why)
