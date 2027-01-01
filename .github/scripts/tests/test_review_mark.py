#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
import time
from pathlib import Path
from typing import Any

import pytest
from scripts_common import FakeGH, stub_env

SCRIPT = Path(__file__).resolve().parents[1] / "review_mark.sh"

EARLIER = "2026-12-31T15:00:00Z"
LATER = "2026-12-31T15:10:00Z"


def review(
    title: str | None = "Confidence Score: 5/5",
    *,
    started: str = EARLIER,
    key: str = "12:main",
    app: str = "sedosaur",
    conclusion: str | None = "success",
) -> dict[str, Any]:
    """A check run of a Sedosaur review."""
    return {
        "app": {"slug": app},
        "external_id": key,
        "started_at": started,
        "conclusion": conclusion,
        "output": {"title": title},
    }


class Harness:
    """A fake gh serving pull request 12 and the reviews of its head."""

    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.env = stub_env(
            self.gh.bin_dir, PR="12", GITHUB_REPOSITORY="synnaxlabs/synnax"
        )
        self.labels("console", "review/human")
        self.reviews(review())

    def labels(self, *labels: str) -> None:
        pull = {
            "head": {"sha": "head"},
            "base": {"ref": "main"},
            "labels": [{"name": n} for n in labels],
        }
        self.gh.serve("api */pulls/12", pull)

    def reviews(self, *runs: dict[str, Any]) -> None:
        self.gh.serve("api */commits/head/check-runs*", {"check_runs": list(runs)})

    def run(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(SCRIPT)], env=self.env, capture_output=True, text=True
        )

    def mark(self) -> str:
        """Runs the script and returns the mark it prints."""
        result = self.run()
        assert result.returncode == 0, result.stderr
        return result.stdout.split()[0]


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestReviewMark:
    """Tests for reading whether a pull request waits on a human review."""

    def test_should_mark_a_human_review_scored_5(self, harness: Harness) -> None:
        assert harness.mark() == "human"

    def test_should_print_the_time_before_the_read(self, harness: Harness) -> None:
        before = int(time.time())
        at = int(harness.run().stdout.split()[1])
        assert before <= at <= int(time.time())

    @pytest.mark.parametrize("labels", [["review/bot"], ["review/humane"], []])
    def test_should_read_no_score_without_the_label(
        self, harness: Harness, labels: list[str]
    ) -> None:
        harness.labels(*labels)
        assert harness.mark() == "none"
        assert len(harness.gh.calls()) == 1

    @pytest.mark.parametrize(
        "runs",
        [
            [],
            [review("Confidence Score: 4/5")],
            [review("The review ended with failure", conclusion="failure")],
            [review(app="other")],
            [review(key="13:main")],
            [review(key="12:release/0.62")],
        ],
    )
    def test_should_not_mark_a_head_without_a_5(
        self, harness: Harness, runs: list[dict[str, Any]]
    ) -> None:
        harness.reviews(*runs)
        assert harness.mark() == "none"

    @pytest.mark.parametrize(
        ("newest", "mark"),
        [
            (review("Confidence Score: 4/5", started=LATER), "none"),
            (review(None, started=LATER, conclusion=None), "none"),
            (review(started=LATER), "human"),
        ],
    )
    def test_should_follow_the_newest_review(
        self, harness: Harness, newest: dict[str, Any], mark: str
    ) -> None:
        older = "Confidence Score: 4/5" if mark == "human" else "Confidence Score: 5/5"
        harness.reviews(newest, review(older))
        assert harness.mark() == mark

    def test_should_mark_before_the_check_run_completes(self, harness: Harness) -> None:
        harness.reviews(review(conclusion=None))
        assert harness.mark() == "human"

    @pytest.mark.parametrize("call", ["api */pulls/12", "api */check-runs*"])
    def test_should_fail_when_a_read_fails(self, harness: Harness, call: str) -> None:
        harness.gh.fail(call, "gh: Not Found (HTTP 404)")
        result = harness.run()
        assert result.returncode != 0
        assert result.stdout == ""
