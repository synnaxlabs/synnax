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

SCRIPT = Path(__file__).resolve().parents[1] / "hold_pulled.sh"
SINCE = "2026-12-07T20:00:00Z"


def removed(at: str, reason: str, kind: str, login: str) -> dict[str, Any]:
    return {
        "__typename": "RemovedFromMergeQueueEvent",
        "createdAt": at,
        "reason": reason,
        "actor": {"__typename": kind, "login": login},
    }


def added(at: str, kind: str) -> dict[str, Any]:
    return {
        "__typename": "AddedToMergeQueueEvent",
        "createdAt": at,
        "actor": {"__typename": kind},
    }


def timeline(*nodes: dict[str, Any]) -> dict[str, Any]:
    items = {"timelineItems": {"nodes": list(nodes)}}
    return {"data": {"repository": {"pullRequest": items}}}


PULLED = removed("2026-12-07T20:02:32Z", "manual", "User", "pjdotson")


class Harness:
    def __init__(self, path: Path) -> None:
        self.gh = FakeGH(path)
        self.gh.serve("api */issues/7/labels")
        self.gh.serve("api */issues/7/comments")
        self.gh.serve("api */dispatches")
        self.env = {
            **os.environ,
            "PATH": f"{self.gh.bin_dir}:{os.environ['PATH']}",
            "GITHUB_REPOSITORY": "synnaxlabs/synnax",
            "REF": "main",
            "HOLD_POLLS": "3",
            "HOLD_POLL_DELAY": "0",
        }

    def run(self, since: str = SINCE) -> str:
        out = subprocess.run(
            [str(SCRIPT), "7", since],
            env=self.env,
            capture_output=True,
            text=True,
            check=True,
        )
        return out.stdout.strip()

    def wrote(self) -> list[str]:
        return [c[1] for c in self.gh.calls() if c[1] != "graphql"]


@pytest.fixture
def harness(tmp_path: Path) -> Harness:
    return Harness(tmp_path)


class TestHoldPulled:
    def test_holds_a_pull_request_a_person_removed(self, harness: Harness) -> None:
        """Should label, comment, and start the gate and Merge - Auto."""
        harness.gh.serve("api graphql", timeline(PULLED))
        assert harness.run() == "held: pjdotson removed it"
        assert harness.wrote() == [
            "repos/synnaxlabs/synnax/issues/7/labels",
            "repos/synnaxlabs/synnax/issues/7/comments",
            "repos/synnaxlabs/synnax/actions/workflows/check.review.yaml/dispatches",
            "repos/synnaxlabs/synnax/actions/workflows/merge.auto.yaml/dispatches",
        ]

    def test_leaves_a_pull_request_a_person_added_back(self, harness: Harness) -> None:
        """Should treat a removal and a re-add by a person as a reorder."""
        moved = added("2026-12-07T20:03:27Z", "User")
        harness.gh.serve("api graphql", timeline(PULLED, moved))
        assert harness.run() == "unchanged: a person added it back"
        assert harness.wrote() == []

    def test_holds_a_pull_request_a_bot_added_back(self, harness: Harness) -> None:
        """Should hold a pull request that a bot queued again after the removal."""
        requeued = added("2026-12-07T20:03:27Z", "Bot")
        harness.gh.serve("api graphql", timeline(PULLED, requeued))
        assert harness.run() == "held: pjdotson removed it"

    @pytest.mark.parametrize(
        "event",
        [
            removed(
                "2026-12-07T20:02:32Z", "failed_checks", "Bot", "github-merge-queue"
            ),
            removed("2026-12-07T20:02:32Z", "manual", "Bot", "synnax-claude-code"),
        ],
    )
    def test_leaves_a_removal_by_the_queue_or_a_bot(
        self, harness: Harness, event: dict[str, Any]
    ) -> None:
        harness.gh.serve("api graphql", timeline(event))
        assert harness.run().startswith("unchanged: the Bot")
        assert harness.wrote() == []

    def test_ignores_a_removal_before_since(self, harness: Harness) -> None:
        """Should poll, then give up, when only an older removal exists."""
        old = removed("2026-12-07T19:00:00Z", "manual", "User", "pjdotson")
        harness.gh.serve("api graphql", timeline(old))
        assert harness.run() == f"unchanged: no queue removal since {SINCE}"
        assert len(harness.gh.calls()) == 3

    def test_polls_until_the_removal_shows(self, harness: Harness) -> None:
        """Should read the timeline again while the removal does not show yet."""
        harness.gh.serve_each("api graphql", timeline(), timeline(PULLED))
        assert harness.run() == "held: pjdotson removed it"

    def test_holds_a_removal_long_before_the_run(self, harness: Harness) -> None:
        """Should count a removal after since, however late the run starts."""
        harness.gh.serve("api graphql", timeline(PULLED))
        assert harness.run("2026-12-07T20:01:00Z") == "held: pjdotson removed it"

    @pytest.mark.parametrize(
        "since", ["", "2026-12-07 20:00:00", "2026-12-07T20:00:00+00:00", "now"]
    )
    def test_rejects_a_bad_since(self, harness: Harness, since: str) -> None:
        """Should fail before it reads the timeline."""
        with pytest.raises(subprocess.CalledProcessError):
            harness.run(since)
        assert harness.gh.calls() == []
