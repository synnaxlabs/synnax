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

import pytest
from scripts_common import FakeGH, stub_env

SCRIPT = Path(__file__).resolve().parents[1] / "checkout_pull.sh"
PULL = "api */pulls/7"
CHECKOUT = ["pr", "checkout", "7"]
NO_BRANCH = "fatal: couldn't find remote ref refs/heads/agent/fix"


class Harness:
    """Runs the script against a fake gh that serves one open pull request."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.gh.serve(PULL, {"state": "open"})
        self.gh.serve("pr checkout")
        self.output = path / "output"
        self.output.touch()

    def run(self) -> subprocess.CompletedProcess[str]:
        env = stub_env(
            self.gh.bin_dir,
            GITHUB_REPOSITORY="synnaxlabs/synnax",
            GITHUB_OUTPUT=str(self.output),
        )
        return subprocess.run(
            [str(SCRIPT), "7"], env=env, capture_output=True, text=True
        )


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestCheckoutPull:
    def test_should_check_out_an_open_pull_request(self, harness: Harness) -> None:
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert CHECKOUT in harness.gh.calls()
        assert harness.output.read_text() == ""

    def test_should_check_out_nothing_of_a_closed_pull_request(
        self, harness: Harness
    ) -> None:
        harness.gh.serve(PULL, {"state": "closed"})
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert CHECKOUT not in harness.gh.calls()
        assert harness.output.read_text() == "closed=true\n"
        assert "Pull request #7 is no longer open" in result.stdout

    def test_should_succeed_when_the_pull_request_closes_during_the_checkout(
        self, harness: Harness
    ) -> None:
        harness.gh.serve_each(PULL, {"state": "open"}, {"state": "closed"})
        harness.gh.fail("pr checkout", NO_BRANCH)
        result = harness.run()
        assert result.returncode == 0, result.stderr
        assert harness.output.read_text() == "closed=true\n"

    def test_should_fail_when_an_open_pull_request_has_no_branch(
        self, harness: Harness
    ) -> None:
        harness.gh.fail("pr checkout", NO_BRANCH)
        result = harness.run()
        assert result.returncode != 0
        assert NO_BRANCH in result.stderr
        assert harness.output.read_text() == ""

    def test_should_fail_when_the_state_cannot_be_read(self, harness: Harness) -> None:
        harness.gh.fail(PULL, "gh: Not Found (HTTP 404)")
        result = harness.run()
        assert result.returncode != 0
        assert CHECKOUT not in harness.gh.calls()
        assert harness.output.read_text() == ""
