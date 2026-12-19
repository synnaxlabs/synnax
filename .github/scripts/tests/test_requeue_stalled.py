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

import requeue_stalled
from requeue_stalled import Lost, requeue, rerun_relay, stalled, sweep, ungated

REPO = "synnaxlabs/synnax"
# The merge group of #9065 on 2026-12-02: seven apps added suites at 17:06 and GitHub
# started no workflow.
NOW = datetime(2026, 12, 2, 17, 27, tzinfo=UTC)


def entry(
    position: int,
    number: int,
    *,
    state: str = "AWAITING_CHECKS",
    created: str = "2026-12-02T17:06:11Z",
    suites: int = 7,
    actions: int = 0,
    base: str = "main",
    gate: str | None = None,
) -> dict[str, Any]:
    return {
        "position": position,
        "state": state,
        "pullRequest": {
            "id": f"PR_{number}",
            "number": number,
            "headRefOid": f"{number:040d}",
            "baseRefName": base,
        },
        "headCommit": {
            "oid": f"{position:040x}",
            "checkSuites": {"nodes": [{"createdAt": created}] * suites},
            "actions": {"totalCount": actions},
            "status": {"context": {"state": gate} if gate else None},
        },
    }


STALLED = entry(1, 9065)
STARTED = entry(1, 9066, actions=3, gate="PENDING")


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
        {"createdAt": "2026-12-02T17:26:00Z"}
    )
    assert stalled([e], NOW) is e


def test_stalled_skips_a_group_with_no_suites() -> None:
    assert stalled([entry(1, 9065, suites=0)], NOW) is None


def test_stalled_skips_entries_not_awaiting_checks() -> None:
    assert stalled([entry(1, 9065, state="UNMERGEABLE")], NOW) is None
    unbuilt = entry(1, 9065, state="QUEUED")
    unbuilt["headCommit"] = None
    assert stalled([unbuilt], NOW) is None


def test_stalled_skips_a_stacked_pull_request() -> None:
    child = entry(1, 9065, base="parent")
    later = entry(2, 8476)
    assert stalled([child, later], NOW) is later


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
    assert line == (
        "Requeued #8476 at the back: no CI run started in 20 minutes. "
        f"https://github.com/{REPO}/pull/8476"
    )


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


# Relay run 50419271026 of #12576: its checkout timed out, so the Review gate never
# ran.
def relay(
    *,
    status: str = "completed",
    conclusion: str | None = "failure",
    attempt: int = 1,
    updated: str = "2026-12-02T17:20:00Z",
) -> str:
    return json.dumps(
        {
            "id": 50419271026,
            "status": status,
            "conclusion": conclusion,
            "run_attempt": attempt,
            "updated_at": updated,
            "html_url": "https://github.com/synnaxlabs/synnax/actions/runs/50419271026",
        }
    )


GATED = entry(1, 9066, actions=3, gate="SUCCESS")
UNGATED = entry(2, 12576, actions=3)


def test_ungated_finds_groups_with_no_review_gate() -> None:
    assert ungated([UNGATED, GATED, entry(3, 9000, state="UNMERGEABLE")]) == [UNGATED]


def test_ungated_counts_a_pending_review_gate() -> None:
    assert ungated([entry(1, 9066, gate="PENDING")]) == []


def test_rerun_relay_reruns_a_failed_relay() -> None:
    read = Api(relay())
    rerun = Api("")
    result = rerun_relay(read, rerun, REPO, [GATED, UNGATED], NOW)
    assert result == (
        "Reran the failed relay of #12576. "
        "https://github.com/synnaxlabs/synnax/actions/runs/50419271026",
        False,
    )
    assert read.calls[0][0] == (
        f"repos/{REPO}/actions/workflows/relay.merge-group.yaml/runs"
        f"?head_sha={2:040x}&event=merge_group&per_page=1"
    )
    assert rerun.calls == [
        (f"repos/{REPO}/actions/runs/50419271026/rerun-failed-jobs", "-X", "POST")
    ]


def test_rerun_relay_reruns_a_timed_out_relay() -> None:
    rerun = Api("")
    assert rerun_relay(Api(relay(conclusion="timed_out")), rerun, REPO, [UNGATED], NOW)
    assert len(rerun.calls) == 1


def test_rerun_relay_skips_a_relay_that_passed_or_runs() -> None:
    running = relay(status="in_progress", conclusion=None)
    read = Api(relay(conclusion="success"), running)
    rerun = Api()
    later = entry(3, 9000, actions=3)
    assert rerun_relay(read, rerun, REPO, [UNGATED, later], NOW) is None
    assert rerun.calls == []


def test_rerun_relay_skips_a_group_with_no_relay_run() -> None:
    rerun = Api()
    assert rerun_relay(Api("null"), rerun, REPO, [UNGATED], NOW) is None
    assert rerun.calls == []


def test_rerun_relay_asks_a_person_after_the_last_attempt() -> None:
    rerun = Api()
    result = rerun_relay(Api(relay(attempt=3)), rerun, REPO, [UNGATED], NOW)
    assert result is not None
    assert result[0].startswith("The relay of #12576 failed 3 times")
    assert result[1] is True
    assert rerun.calls == []


def test_rerun_relay_asks_only_while_the_last_failure_is_recent() -> None:
    old = relay(attempt=3, updated="2026-12-02T17:00:00Z")
    assert rerun_relay(Api(old), Api(), REPO, [UNGATED], NOW) is None


def test_sweep_reads_once_and_writes_nothing_when_no_group_stalled() -> None:
    read = Api(queue(STARTED))
    write = Api()
    assert sweep(read, write, Api(), REPO, NOW) is None
    assert len(read.calls) == 1
    assert write.calls == []


def test_sweep_requeues_the_stalled_group() -> None:
    read = Api(queue(STARTED, entry(2, 8476)))
    write = Api("{}", "{}")
    result = sweep(read, write, Api(), REPO, NOW, no_sleep)
    assert result is not None
    assert result[0].startswith("Requeued #8476")
    assert result[1] is True
    assert "owner=synnaxlabs" in read.calls[0]


def test_sweep_reruns_a_failed_relay_when_no_group_stalled() -> None:
    read = Api(queue(GATED, UNGATED), relay())
    rerun = Api("")
    result = sweep(read, Api(), rerun, REPO, NOW)
    assert result is not None
    assert result[0].startswith("Reran the failed relay of #12576")
    assert len(rerun.calls) == 1


def test_main_prints_a_rerun_only_to_stderr(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setenv("RERUN_TOKEN", "token")
    monkeypatch.setattr(requeue_stalled, "sweep", lambda *_: ("Reran", False))
    requeue_stalled.main()
    out = capsys.readouterr()
    assert out.out == ""
    assert out.err == "Reran\n"


def test_main_prints_a_link_to_a_lost_pull_request(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    def lost(*_: Any) -> None:
        raise Lost(9065)

    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setenv("RERUN_TOKEN", "token")
    monkeypatch.setattr(requeue_stalled, "sweep", lost)
    with pytest.raises(SystemExit):
        requeue_stalled.main()
    assert capsys.readouterr().out == (
        "Could not requeue #9065: it may be out of the merge queue. Check it and add "
        f"it again by hand. https://github.com/{REPO}/pull/9065\n"
    )
