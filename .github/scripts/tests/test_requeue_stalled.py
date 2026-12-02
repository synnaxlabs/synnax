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
from datetime import UTC, datetime
from typing import Any

import pytest

from requeue_stalled import Lost, requeue, stalled, sweep

REPO = "synnaxlabs/synnax"
# The merge group of #9065 on 2026-12-02: seven apps added suites at 17:06 and GitHub
# started no workflow.
NOW = datetime(2026, 12, 2, 17, 27, tzinfo=UTC)
APPS = ("vercel", "cursor", "claude", "greptile-apps", "codecov", "sedosaur")


def entry(
    position: int,
    number: int,
    *,
    state: str = "AWAITING_CHECKS",
    created: str = "2026-12-02T17:06:11Z",
    apps: tuple[str, ...] = APPS,
) -> dict[str, Any]:
    return {
        "position": position,
        "state": state,
        "pullRequest": {
            "id": f"PR_{number}",
            "number": number,
            "headRefOid": f"{number:040d}",
        },
        "headCommit": {
            "oid": f"{position:040x}",
            "checkSuites": {
                "nodes": [{"createdAt": created, "app": {"slug": a}} for a in apps]
            },
        },
    }


STALLED = entry(1, 9065)
STARTED = entry(1, 9066, apps=(*APPS, "github-actions"))


class Api:
    """Records gh api calls and answers them in order. An answer that is an exception
    is raised."""

    def __init__(self, *answers: str | Exception) -> None:
        self.answers = list(answers)
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        answer = self.answers.pop(0)
        if isinstance(answer, Exception):
            raise answer
        return answer


def queue(*entries: dict[str, Any]) -> str:
    nodes = {"nodes": list(entries)}
    return json.dumps({"data": {"repository": {"mergeQueue": {"entries": nodes}}}})


def failed() -> subprocess.CalledProcessError:
    return subprocess.CalledProcessError(1, ["gh", "api"])


def queued(entry: bool) -> str:
    pull = {"mergeQueueEntry": {"position": 1} if entry else None}
    return json.dumps({"data": {"repository": {"pullRequest": pull}}})


def no_sleep(_: float) -> None:
    pass


def test_stalled_finds_a_group_without_actions() -> None:
    assert stalled([STALLED], NOW) is STALLED


def test_stalled_skips_a_group_with_actions() -> None:
    assert stalled([STARTED], NOW) is None


def test_stalled_waits_until_the_group_is_old_enough() -> None:
    # The slowest Actions suite of two weeks of merge groups came after 12 minutes.
    young = entry(1, 9065, created="2026-12-02T17:14:00Z")
    assert stalled([young], NOW) is None


def test_stalled_dates_the_group_by_its_oldest_suite() -> None:
    e = entry(1, 9065)
    e["headCommit"]["checkSuites"]["nodes"].append(
        {"createdAt": "2026-12-02T17:26:00Z", "app": {"slug": "linear-code"}}
    )
    assert stalled([e], NOW) is e


def test_stalled_skips_a_group_with_no_suites() -> None:
    assert stalled([entry(1, 9065, apps=())], NOW) is None


def test_stalled_skips_entries_not_awaiting_checks() -> None:
    assert stalled([entry(1, 9065, state="UNMERGEABLE")], NOW) is None
    unbuilt = entry(1, 9065, state="QUEUED")
    unbuilt["headCommit"] = None
    assert stalled([unbuilt], NOW) is None


def test_stalled_returns_the_lowest_position() -> None:
    later = entry(2, 8476)
    assert stalled([entry(3, 9000), later, STARTED], NOW) is later


def test_requeue_jumps_the_first_entry() -> None:
    api = Api("{}", "{}")
    line = requeue(Api(), api, REPO, STALLED)
    assert "dequeuePullRequest" in api.calls[0][2]
    assert "id=PR_9065" in api.calls[0]
    assert "jump=true" in api.calls[1]
    assert line.startswith("Requeued #9065 at the front")


def test_requeue_does_not_jump_a_later_entry() -> None:
    api = Api("{}", "{}")
    line = requeue(Api(), api, REPO, entry(2, 8476))
    assert "jump=false" in api.calls[1]
    assert line.startswith("Requeued #8476 at the back:")


def test_requeue_retries_a_failed_add() -> None:
    read = Api(queued(False))
    write = Api("{}", failed(), "{}")
    line = requeue(read, write, REPO, STALLED, no_sleep)
    assert write.calls[1] == write.calls[2]
    assert line.startswith("Requeued #9065 at the front")


def test_requeue_accepts_a_failed_add_that_landed() -> None:
    write = Api("{}", failed())
    line = requeue(Api(queued(True)), write, REPO, STALLED, no_sleep)
    assert len(write.calls) == 2
    assert line.startswith("Requeued #9065 at the front")


def test_requeue_falls_back_to_the_async_merge_api() -> None:
    read = Api(queued(False), queued(False), queued(False))
    write = Api("{}", failed(), failed(), failed(), "{}")
    line = requeue(read, write, REPO, STALLED, no_sleep)
    assert write.calls[4] == (
        f"repos/{REPO}/pulls/9065/merge-async",
        *("-X", "PUT", "-f", "merge_action=merge_queue"),
        *("-f", f"sha={9065:040d}"),
    )
    assert "asynchronous merge API" in line


def test_requeue_raises_lost_when_every_add_fails() -> None:
    read = Api(*[queued(False)] * 3, failed())
    write = Api("{}", *[failed()] * 4)
    with pytest.raises(Lost) as e:
        requeue(read, write, REPO, STALLED, no_sleep)
    assert e.value.args == (9065,)


def test_requeue_stops_when_the_dequeue_fails() -> None:
    write = Api(failed())
    with pytest.raises(subprocess.CalledProcessError):
        requeue(Api(queued(True)), write, REPO, STALLED, no_sleep)
    assert len(write.calls) == 1


def test_requeue_raises_lost_when_a_failed_dequeue_cannot_be_checked() -> None:
    with pytest.raises(Lost):
        requeue(Api(failed()), Api(failed()), REPO, STALLED, no_sleep)


def test_requeue_adds_after_a_failed_dequeue_that_landed() -> None:
    write = Api(failed(), "{}")
    line = requeue(Api(queued(False)), write, REPO, STALLED, no_sleep)
    assert "enqueuePullRequest" in write.calls[1][2]
    assert line.startswith("Requeued #9065")


def test_stalled_reads_a_suite_with_no_app_as_not_actions() -> None:
    e = entry(1, 9065)
    e["headCommit"]["checkSuites"]["nodes"].append(
        {"createdAt": "2026-12-02T17:06:11Z", "app": None}
    )
    assert stalled([e], NOW) is e


def test_sweep_reads_once_and_writes_nothing_when_no_group_stalled() -> None:
    read = Api(queue(STARTED))
    write = Api()
    assert sweep(read, write, REPO, NOW) is None
    assert len(read.calls) == 1
    assert write.calls == []


def test_sweep_requeues_the_stalled_group() -> None:
    read = Api(queue(STARTED, entry(2, 8476)))
    write = Api("{}", "{}")
    line = sweep(read, write, REPO, NOW, no_sleep)
    assert line is not None
    assert line.startswith("Requeued #8476")
    assert "owner=synnaxlabs" in read.calls[0]
